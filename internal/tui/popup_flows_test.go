package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// assertPopupOver checks that view shows a popup titled title over the
// screen whose top border carries origin: the popup's border sits inside
// the frame, and the origin's top border is still on the first panel line.
func assertPopupOver(t *testing.T, view, title, origin string) {
	t.Helper()
	plain := ansi.Strip(view)
	lines := strings.Split(plain, "\n")
	if len(lines) < 3 || !strings.Contains(lines[1], "┤ "+origin+" ├") {
		t.Fatalf("origin %q is not behind the popup:\n%s", origin, plain)
	}
	found := false
	for _, line := range lines[2 : len(lines)-1] {
		if i := strings.Index(line, "╭─┤ "+title); i > 0 {
			found = true
		}
	}
	if !found {
		t.Fatalf("no popup %q over the screen:\n%s", title, plain)
	}
	if !strings.Contains(lines[len(lines)-1], "╰") {
		t.Fatalf("the screen's bottom border is hidden:\n%s", plain)
	}
}

// popupLines is the text inside the popup titled title, one entry per row,
// without its borders or the screen around it.
func popupLines(t *testing.T, view, title string) []string {
	t.Helper()
	lines := strings.Split(ansi.Strip(view), "\n")
	for i, line := range lines {
		at := strings.Index(line, "╭─┤ "+title)
		if at < 0 {
			continue
		}
		x := ansi.StringWidth(line[:at])
		end := strings.Index(line, "╮")
		w := ansi.StringWidth(line[:end]) + 1 - x
		var out []string
		for _, row := range lines[i+1:] {
			cell := ansi.Cut(row, x, x+w)
			if strings.HasPrefix(cell, "╰") {
				return out
			}
			out = append(out, strings.TrimSpace(strings.Trim(cell, "│")))
		}
		return out
	}
	t.Fatalf("no popup %q:\n%s", title, ansi.Strip(view))
	return nil
}

// popupJoined is the popup's text with its wrapped rows joined, for
// paths and links that wrap mid-word.
func popupJoined(t *testing.T, view, title string) string {
	t.Helper()
	return strings.Join(popupLines(t, view, title), "")
}

func esc() tea.KeyMsg   { return tea.KeyMsg{Type: tea.KeyEsc} }
func enter() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }

func TestSharePopupOpensOverFiles(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("s"))
	if a.buckets.share == nil {
		t.Fatal("share did not open")
	}
	assertPopupOver(t, a.View(), "Share link", "Files")
	step(&a, esc())
	if a.buckets.share != nil && a.buckets.share.active {
		t.Fatal("Esc on the expiry choice closes the popup")
	}
}

func TestShareCustomDurationAsksBeforeDiscarding(t *testing.T) {
	m, _ := newTestShare(time.Time{})
	for range 3 {
		m, _ = m.Update(shareKey("down"))
	}
	m, _ = m.Update(shareKey("enter"))
	m, _ = m.Update(shareKey("2"))
	m, _ = m.Update(shareKey("esc"))
	if m.stage != shareCustom || !strings.Contains(ansi.Strip(m.View(100, 29)), discardQuestion) {
		t.Fatalf("Esc with a typed duration must ask:\n%s", ansi.Strip(m.View(100, 29)))
	}
	m, _ = m.Update(shareKey("n"))
	if m.stage != shareCustom || m.customInput.Value() != "2" {
		t.Fatal("n keeps the typed duration")
	}
	m, _ = m.Update(shareKey("esc"))
	m, _ = m.Update(shareKey("y"))
	if m.stage != shareChoose || m.customInput.Value() != "" {
		t.Fatal("y discards and steps back to the choices")
	}
	// An empty field steps back at once.
	m, _ = m.Update(shareKey("enter"))
	m, _ = m.Update(shareKey("esc"))
	if m.stage != shareChoose {
		t.Fatal("Esc on an empty duration steps back without asking")
	}
}

func TestPathPopupShowsAndCopiesThePath(t *testing.T) {
	a := layoutApp(100, 30)
	var copied string
	a.buckets.copyText = func(s string) error { copied = s; return nil }
	step(&a, key("i"))
	view := a.View()
	assertPopupOver(t, view, "Full path", "Files")
	if !strings.Contains(popupJoined(t, view, "Full path"), "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip") || !strings.Contains(ansi.Strip(view), "c copy") {
		t.Fatalf("path popup:\n%s", ansi.Strip(view))
	}
	step(&a, key("c"))
	if copied != "s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip" || !strings.Contains(ansi.Strip(a.View()), "Path copied.") {
		t.Fatalf("copied %q:\n%s", copied, ansi.Strip(a.View()))
	}
	step(&a, esc())
	if a.buckets.inspectText != "" || strings.Contains(ansi.Strip(a.View()), "Full path") {
		t.Fatal("Esc closes the path popup")
	}
}
