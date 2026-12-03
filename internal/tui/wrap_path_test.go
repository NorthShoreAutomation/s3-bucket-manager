package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// A path too long for its line breaks after a slash and keeps its indent,
// so folder names in dialogs never split mid-word.
func TestWrapBreaksLongPathsAfterASlash(t *testing.T) {
	line := "  s3://acme-client-delivery/clients/globex/projects/2026-03_spring-campaign/"
	got := wrap(line, 60)
	if len(got) < 2 {
		t.Fatalf("expected the path to wrap, got %q", got)
	}
	for i, l := range got {
		if ansi.StringWidth(l) > 60 {
			t.Errorf("line %d is wider than 60: %q", i, l)
		}
		if !strings.HasPrefix(l, "  ") {
			t.Errorf("line %d lost the indent: %q", i, l)
		}
		if i < len(got)-1 && !strings.HasSuffix(l, "/") {
			t.Errorf("line %d breaks mid-name: %q", i, l)
		}
	}
	if strings.Join(strings.Fields(strings.Join(got, "")), "") != strings.TrimSpace(line) {
		t.Fatalf("path text changed: %q", got)
	}
}
