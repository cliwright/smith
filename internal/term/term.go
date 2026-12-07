// Package term is smith's minimal terminal styling: ANSI colors when the
// output is a real terminal (and NO_COLOR is unset), plain text otherwise.
// Hand-rolled on purpose — no dependency, and every style decision funnels
// through one Style value, so tests (writing to buffers) always see plain
// output.
package term

import (
	"io"
	"os"
	"strconv"
	"time"
)

const (
	reset   = "\x1b[0m"
	bold    = "\x1b[1m"
	faint   = "\x1b[2m"
	red     = "\x1b[31m"
	green   = "\x1b[32m"
	cyan    = "\x1b[36m"
	boldred = "\x1b[1;31m"
)

// Style renders colored text when enabled, plain text otherwise. The zero
// value is plain, so plans and tests that never set a Style get uncolored
// output by default.
type Style struct {
	Enabled bool
}

// For returns the Style for a writer: enabled when w is a character device
// (a real terminal) and NO_COLOR is unset. Pipes, redirects, and buffers
// (tests) disable styling — piped output stays machine-readable.
func For(w io.Writer) Style {
	if os.Getenv("NO_COLOR") != "" {
		return Style{}
	}
	file, ok := w.(*os.File)
	if !ok {
		return Style{}
	}
	info, err := file.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return Style{}
	}
	return Style{Enabled: true}
}

func wrap(enabled bool, code, text string) string {
	if !enabled || text == "" {
		return text
	}
	return code + text + reset
}

func (s Style) Bold(text string) string  { return wrap(s.Enabled, bold, text) }
func (s Style) Dim(text string) string   { return wrap(s.Enabled, faint, text) }
func (s Style) Green(text string) string { return wrap(s.Enabled, green, text) }
func (s Style) Red(text string) string   { return wrap(s.Enabled, red, text) }
func (s Style) Cyan(text string) string  { return wrap(s.Enabled, cyan, text) }

// BoldRed styles failure markers.
func (s Style) BoldRed(text string) string { return wrap(s.Enabled, boldred, text) }

// Header styles the "==> project:target" node headers (bold cyan).
func (s Style) Header(text string) string {
	return wrap(s.Enabled, bold+"\x1b[36m", text)
}

// FormatDuration renders a duration at 100ms granularity in seconds
// ("0.4s"); anything finer reads as "<0.1s" instead of "0s".
func FormatDuration(d time.Duration) string {
	rounded := d.Round(100 * time.Millisecond)
	if rounded <= 0 {
		return "<0.1s"
	}
	return strconv.FormatFloat(float64(rounded)/float64(time.Second), 'f', -1, 64) + "s"
}
