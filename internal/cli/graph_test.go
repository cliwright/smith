package cli

import (
	"slices"
	"testing"

	"github.com/cliwright/smith/internal/discovery"
)

// graphProjects is the fruit line, upstream first: libs/oranges <- {apples,
// grapes} <- services/bananas, plus an unrelated project outside any
// closure.
func graphProjects() []discovery.Project {
	return []discovery.Project{
		project("libs/oranges", "oranges", "python/astral/lib@1"),
		projectWithDeps("libs/apples", "apples", "python/astral/lib@1", "libs/oranges"),
		projectWithDeps("libs/grapes", "grapes", "python/astral/lib@1", "libs/oranges"),
		projectWithDeps("services/bananas", "bananas", "python/astral/service@2", "libs/apples", "libs/grapes"),
		project("tools/standalone", "standalone", "go/std/tool@1"),
	}
}

func seedOf(t *testing.T, projects []discovery.Project, ref string) discovery.Project {
	t.Helper()
	p, ok := projectByRef(projects, ref)
	if !ok {
		t.Fatalf("no project %q in fixture", ref)
	}
	return p
}

func downstreamRefs(t *testing.T, projects []discovery.Project, seedRefs ...string) []string {
	t.Helper()
	var seeds []discovery.Project
	for _, ref := range seedRefs {
		seeds = append(seeds, seedOf(t, projects, ref))
	}
	closure, err := downstreamClosure(projects, seeds)
	if err != nil {
		t.Fatalf("downstreamClosure(%v): %v", seedRefs, err)
	}
	return projectRefs(closure)
}

func TestDownstreamClosure(t *testing.T) {
	t.Run("transitive closure dependency-first with diamond", func(t *testing.T) {
		got := downstreamRefs(t, graphProjects(), "libs/oranges")
		want := []string{"libs/oranges", "libs/apples", "libs/grapes", "services/bananas"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v (seed first, then dependents)", got, want)
		}
	})

	t.Run("mid-chain seed pulls only its own downstream", func(t *testing.T) {
		got := downstreamRefs(t, graphProjects(), "libs/apples")
		want := []string{"libs/apples", "services/bananas"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v (grapes is not downstream of apples)", got, want)
		}
	})

	t.Run("seed without dependents is alone", func(t *testing.T) {
		got := downstreamRefs(t, graphProjects(), "tools/standalone")
		if !slices.Equal(got, []string{"tools/standalone"}) {
			t.Errorf("closure = %v, want [tools/standalone]", got)
		}
	})

	t.Run("multiple seeds fan out and dedupe", func(t *testing.T) {
		got := downstreamRefs(t, graphProjects(), "libs/apples", "libs/grapes")
		want := []string{"libs/apples", "libs/grapes", "services/bananas"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v (bananas reached once, after both seeds)", got, want)
		}
	})

	t.Run("order is independent of input order", func(t *testing.T) {
		projects := graphProjects()
		// Reverse the slice: the closure order must not change.
		for i, j := 0, len(projects)-1; i < j; i, j = i+1, j-1 {
			projects[i], projects[j] = projects[j], projects[i]
		}
		got := downstreamRefs(t, projects, "libs/oranges")
		want := []string{"libs/oranges", "libs/apples", "libs/grapes", "services/bananas"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v regardless of input order", got, want)
		}
	})
}

func upstreamRefs(t *testing.T, projects []discovery.Project, seedRef string) []string {
	t.Helper()
	closure, err := upstreamClosure(projects, seedOf(t, projects, seedRef))
	if err != nil {
		t.Fatalf("upstreamClosure(%s): %v", seedRef, err)
	}
	return projectRefs(closure)
}

func TestUpstreamClosure(t *testing.T) {
	t.Run("transitive closure leaves-first with diamond", func(t *testing.T) {
		got := upstreamRefs(t, graphProjects(), "services/bananas")
		want := []string{"libs/oranges", "libs/apples", "libs/grapes", "services/bananas"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v (leaves first, seed last)", got, want)
		}
	})

	t.Run("mid-chain seed pulls only its own upstream", func(t *testing.T) {
		got := upstreamRefs(t, graphProjects(), "libs/apples")
		want := []string{"libs/oranges", "libs/apples"}
		if !slices.Equal(got, want) {
			t.Errorf("closure = %v, want %v (grapes is not upstream of apples)", got, want)
		}
	})

	t.Run("seed without dependencies is alone", func(t *testing.T) {
		got := upstreamRefs(t, graphProjects(), "tools/standalone")
		if !slices.Equal(got, []string{"tools/standalone"}) {
			t.Errorf("closure = %v, want [tools/standalone]", got)
		}
	})
}
