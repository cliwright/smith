package targetrun

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cliwright/smith/internal/cache"
	"github.com/cliwright/smith/internal/runner"
	"github.com/cliwright/smith/internal/term"
)

// parallelResult is one finished worker's report back to the coordinator.
type parallelResult struct {
	node      Node
	closure   string
	entry     cache.Entry
	cacheable bool
	output    string
	err       error
}

// executeParallel runs the plan's ready-set DAG on a worker pool capped at
// p.Parallel (>= 2): a node starts once all its in-run prerequisites have
// completed (ran successfully or hit the cache). The coordinator alone
// touches chain, p.Cache, stats, and out; workers run steps into a private
// buffer and report back on results. On the first failure the coordinator
// stops starting new work, lets in-flight workers finish uncancelled, saves
// what succeeded, and returns the first error.
func (p *Plan) executeParallel(ctx context.Context, r Runner, absRoot string, out io.Writer) (Stats, error) {
	var stats Stats
	chain := map[Node]string{}
	changed := false

	dependents := map[Node][]Node{}
	remaining := map[Node]int{}
	for _, n := range p.order {
		seen := map[Node]bool{}
		for _, dep := range p.edges[n] {
			if seen[dep] {
				continue
			}
			seen[dep] = true
			remaining[n]++
			dependents[dep] = append(dependents[dep], n)
		}
	}
	var ready []Node
	for _, n := range p.order {
		if remaining[n] == 0 {
			ready = append(ready, n)
		}
	}

	markDone := func(n Node) {
		for _, d := range dependents[n] {
			remaining[d]--
			if remaining[d] == 0 {
				ready = append(ready, d)
			}
		}
	}

	results := make(chan parallelResult, p.Parallel)
	inFlight := 0
	failed := false
	var firstErr error

	for !failed || inFlight > 0 {
		for !failed && inFlight < p.Parallel && len(ready) > 0 {
			n := ready[0]
			ready = ready[1:]

			nr, err := p.prepareNode(n, absRoot)
			if err != nil {
				failed, firstErr = true, err
				break
			}
			closure, err := p.computeClosure(n, nr, absRoot, chain)
			if err != nil {
				failed, firstErr = true, err
				break
			}
			hit, err := p.cacheHit(n, nr, closure)
			if err != nil {
				failed, firstErr = true, fmt.Errorf("%s: %w", n, err)
				break
			}
			if hit {
				fmt.Fprintf(out, "%s%s\n", p.Style.Header(fmt.Sprintf("==> %s", n)), p.Style.Dim(" (cached)"))
				chain[n] = closure
				stats.Cached++
				markDone(n)
				continue
			}

			inFlight++
			go p.runParallelNode(ctx, r, n, nr, closure, results)
		}
		if inFlight == 0 {
			break
		}

		res := <-results
		inFlight--
		_, _ = io.WriteString(out, res.output)
		if res.err != nil {
			if !failed {
				failed = true
				firstErr = res.err
			}
			continue
		}
		if res.closure != "" {
			chain[res.node] = res.closure
		}
		if res.cacheable {
			p.Cache.Put(res.node.String(), res.entry)
			changed = true
		}
		stats.Ran++
		markDone(res.node)
	}

	if changed {
		if failed {
			_ = p.saveCache(absRoot)
		} else if err := p.saveCache(absRoot); err != nil {
			return stats, err
		}
	}
	if failed {
		return stats, firstErr
	}
	return stats, nil
}

// runParallelNode runs one node's steps sequentially into a single private
// buffer (stdout and stderr share it, so os/exec serves both from one copy
// loop) with /dev/null stdin, then reports the result to the coordinator.
func (p *Plan) runParallelNode(ctx context.Context, r Runner, n Node, nr nodeRun, closure string, results chan<- parallelResult) {
	res := parallelResult{node: n, closure: closure, cacheable: nr.cacheable}

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%s\n", p.Style.Header(fmt.Sprintf("==> %s", n)))
	env := append(os.Environ(), nr.layers...)
	nodeStart := time.Now()
	var runErr error
	for _, step := range nr.steps {
		if !p.Silent {
			fmt.Fprintf(&buf, "%s\n", p.Style.Green("$ "+step))
		}
		opts := runner.Options{
			Dir:    nr.dir,
			Env:    env,
			Stdin:  nil,
			Stdout: &buf,
			Stderr: &buf,
		}
		if err := r.Run(ctx, opts, "sh", "-c", step); err != nil {
			runErr = fmt.Errorf("%s: %w", n, err)
			break
		}
	}
	elapsed := time.Since(nodeStart)
	if runErr != nil {
		fmt.Fprintf(&buf, "%s\n", p.Style.BoldRed(fmt.Sprintf("✗ %s (%s)", n, term.FormatDuration(elapsed))))
		res.err = runErr
		res.output = buf.String()
		results <- res
		return
	}
	fmt.Fprintf(&buf, "%s\n", p.Style.Green(fmt.Sprintf("✓ %s (%s)", n, term.FormatDuration(elapsed))))
	res.output = buf.String()

	if nr.cacheable {
		entry, err := buildEntry(nr.projectDir, nr.generates, closure)
		if err != nil {
			res.err = fmt.Errorf("%s: %w", n, err)
			res.cacheable = false
			results <- res
			return
		}
		res.entry = entry
	}
	results <- res
}
