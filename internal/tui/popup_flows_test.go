package tui

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/progress"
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

// transferScene starts an upload review of a local file over Files and,
// with exists, reports that the destination already exists.
func transferScene(a *App, exists bool) {
	next, _ := a.buckets.prepareLocalUpload("/home/editor/renders/2026-11-2_ACM_v1.zip")
	a.buckets = next
	var etag *string
	if exists {
		tag := "\"etag\""
		etag = &tag
	}
	step(a, transferCheckedMsg{id: a.buckets.transferReview.id, condition: etag})
}

// progressScene shows an upload part way through.
func progressScene(a *App, done int64) {
	snap := &atomic.Pointer[progress.Snapshot]{}
	snap.Store(&progress.Snapshot{Done: done, Total: 56728371})
	a.buckets.transferSnap = snap
	a.buckets.transferLabel = "Uploading 2026-11-2_ACM_v1.zip"
	a.buckets.transferRate = 4.2 * 1024 * 1024
	a.buckets.transferCancel = func() {}
}

func TestTransferReviewOpensOverFilesAndOverwriteNeedsYes(t *testing.T) {
	a := layoutApp(100, 30)
	transferScene(&a, true)
	view := a.View()
	assertPopupOver(t, view, "Upload file", "Files")
	text := strings.Join(popupLines(t, view, "Upload file"), " ")
	for _, want := range []string{"From: /home/editor/renders/2026-11-2_ACM_v1.zip", "→  s3://demo-media-archive/clients/acme/2026-11-2_ACM_v1.zip", "Destination exists", "yes"} {
		if !strings.Contains(text, want) {
			t.Fatalf("review missing %q:\n%s", want, ansi.Strip(view))
		}
	}
	step(&a, enter())
	if a.buckets.transferSnap != nil {
		t.Fatal("overwrite started without yes")
	}
	step(&a, esc())
	if a.buckets.transferReview != nil {
		t.Fatal("Esc closes the review")
	}
}

func TestTransferReviewAsksBeforeDroppingAnEditedPath(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("d"))
	if a.buckets.transferReview == nil || !a.buckets.transferReview.editing {
		t.Fatal("d opens the download review with the path field")
	}
	assertPopupOver(t, a.View(), "Download file", "Files")
	step(&a, key("x"))
	step(&a, esc())
	if a.buckets.transferReview == nil || !strings.Contains(ansi.Strip(a.View()), discardQuestion) {
		t.Fatalf("Esc on an edited path must ask:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if a.buckets.transferReview == nil || !strings.HasSuffix(a.buckets.transferReview.path.Value(), "x") {
		t.Fatal("n keeps the edited path")
	}
	step(&a, esc())
	step(&a, key("y"))
	if a.buckets.transferReview != nil {
		t.Fatal("y discards the review")
	}
	// The suggested path, unchanged, closes at once.
	step(&a, key("d"))
	step(&a, esc())
	if a.buckets.transferReview != nil {
		t.Fatal("Esc with the suggested path closes at once")
	}
}

func TestTransferProgressUpdatesInsideItsPopup(t *testing.T) {
	a := layoutApp(100, 30)
	cancelled := false
	progressScene(&a, 10*1024*1024)
	a.buckets.transferCancel = func() { cancelled = true }
	view := a.View()
	assertPopupOver(t, view, "Uploading", "Files")
	if !strings.Contains(strings.Join(popupLines(t, view, "Uploading"), " "), "18%") {
		t.Fatalf("progress:\n%s", ansi.Strip(view))
	}
	a.buckets.transferSnap.Store(&progress.Snapshot{Done: 40 * 1024 * 1024, Total: 56728371})
	step(&a, transferTickMsg{})
	if text := strings.Join(popupLines(t, a.View(), "Uploading"), " "); !strings.Contains(text, "74%") {
		t.Fatalf("progress did not update in the popup:\n%s", ansi.Strip(a.View()))
	}
	step(&a, esc())
	if cancelled || !strings.Contains(ansi.Strip(a.View()), "Cancel the transfer? y/N") {
		t.Fatalf("Esc must ask first:\n%s", ansi.Strip(a.View()))
	}
	step(&a, key("n"))
	if cancelled || a.buckets.cancelAsk {
		t.Fatal("n keeps the transfer going")
	}
	step(&a, esc())
	step(&a, key("y"))
	if !cancelled {
		t.Fatal("y cancels the transfer")
	}
}
