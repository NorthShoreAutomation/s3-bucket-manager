package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestEmptyFolderShowsOnlyTheMessageAndFolderActions(t *testing.T) {
	a := layoutApp(100, 30)
	a.buckets.browseItems, a.buckets.fullBrowse = nil, nil
	a.buckets.browseCursor = 0
	view := ansi.Strip(a.View())
	if !strings.Contains(view, "This folder is empty") || strings.Contains(view, "NAME") {
		t.Fatalf("empty folder view:\n%s", view)
	}
	hints := bottomBorder(a)
	for _, want := range []string{"u upload", "n folder", "/ filter", "? commands"} {
		if !strings.Contains(hints, want) {
			t.Fatalf("missing %q: %q", want, hints)
		}
	}
	for _, banned := range []string{"d download", "s share", "x delete", "Space select", "i path"} {
		if strings.Contains(hints, banned) {
			t.Fatalf("item action %q hinted in an empty folder: %q", banned, hints)
		}
	}
}

func TestInfoPanelDescribesTheFolderWhenNothingIsFocused(t *testing.T) {
	a := layoutApp(140, 30)
	a.buckets.browseItems, a.buckets.fullBrowse = nil, nil
	a.access.Record("demo-media-archive", "clients/acme/", capListFiles, stateAllowed, sourceProbe, "")
	view := ansi.Strip(a.View())
	for _, want := range []string{"acme/", "0 items", "YOUR ACCESS", "List files"} {
		if !strings.Contains(view, want) {
			t.Fatalf("Info panel missing %q:\n%s", want, view)
		}
	}
	// At the bucket root the folder is the bucket.
	a.buckets.browsePrefix = ""
	if view := ansi.Strip(a.View()); !strings.Contains(view, "│ demo-media-archive") && !strings.Contains(view, "0 items") {
		t.Fatalf("root Info panel:\n%s", view)
	}
}
