package term

import (
	"os"
	"strings"
	"testing"
)

func TestStylePlainWhenDisabled(t *testing.T) {
	s := Style{}
	for name, out := range map[string]string{
		"bold":    s.Bold("x"),
		"dim":     s.Dim("x"),
		"green":   s.Green("x"),
		"red":     s.Red("x"),
		"cyan":    s.Cyan("x"),
		"boldred": s.BoldRed("x"),
		"header":  s.Header("x"),
	} {
		if out != "x" {
			t.Errorf("%s: disabled style changed text to %q", name, out)
		}
	}
}

func TestStyleWrapsWhenEnabled(t *testing.T) {
	s := Style{Enabled: true}
	if got := s.Green("ok"); !strings.HasPrefix(got, "\x1b[32m") || !strings.HasSuffix(got, reset) {
		t.Errorf("green = %q, want ANSI-wrapped", got)
	}
	if got := s.Header("h"); !strings.Contains(got, "\x1b[") || !strings.Contains(got, "h") {
		t.Errorf("header = %q, want ANSI-wrapped", got)
	}
	// Empty text never emits stray codes.
	if got := s.Red(""); got != "" {
		t.Errorf("red(\"\") = %q, want empty", got)
	}
}

func TestForDisablesOnBuffersAndNoColor(t *testing.T) {
	var buf strings.Builder
	if For(&buf).Enabled {
		t.Error("buffer writer enabled styling")
	}
	t.Setenv("NO_COLOR", "1")
	if For(os.Stdout).Enabled {
		t.Error("NO_COLOR set but styling enabled")
	}
}
