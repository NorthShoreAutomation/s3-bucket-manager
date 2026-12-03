package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// hasInfoPanel reports whether a frame shows the Info panel.
func hasInfoPanel(view string) bool { return strings.Contains(ansi.Strip(view), "┤ Info ├") }

func TestNothingToListShowsTheCallToActionWithoutInfo(t *testing.T) {
	for _, name := range []string{"buckets-denied", "buckets-denied-fallback-empty"} {
		for _, size := range [][2]int{{100, 30}, {160, 45}} {
			a := layoutApp(size[0], size[1])
			layoutSceneNamed(t, name).setup(&a)
			view := ansi.Strip(a.View())
			if hasInfoPanel(view) {
				t.Fatalf("%s at %d: Info panel with nothing to describe:\n%s", name, size[0], view)
			}
			for _, want := range []string{"Open a bucket", "Press  o  to open a bucket by name", "e.g. my-bucket or s3://my-bucket/folder/"} {
				if !strings.Contains(view, want) {
					t.Fatalf("%s at %d missing %q:\n%s", name, size[0], want, view)
				}
			}
			// The main panel takes the full width.
			for _, line := range strings.Split(view, "\n")[1:] {
				if w := ansi.StringWidth(line); w != size[0] {
					t.Fatalf("%s at %d: line %d wide: %q", name, size[0], w, line)
				}
			}
		}
	}
}

func TestCallToActionOffersProfilesOnlyWhenThereAreOthers(t *testing.T) {
	a := layoutApp(160, 45)
	layoutSceneNamed(t, "buckets-denied").setup(&a)
	if strings.Contains(ansi.Strip(a.View()), "to switch profile") {
		t.Fatal("offers a profile switch with no other profile")
	}
	step(&a, profileNamesMsg{names: []string{"dev-profile", "review-ro"}})
	if !strings.Contains(ansi.Strip(a.View()), "Press  p  to switch profile") {
		t.Fatalf("no profile line with another profile:\n%s", ansi.Strip(a.View()))
	}
	step(&a, profileNamesMsg{names: []string{"dev-profile"}})
	if strings.Contains(ansi.Strip(a.View()), "to switch profile") {
		t.Fatal("the current profile alone is not another profile")
	}
}

func TestCallToActionUsesTheAccentNotTheErrorColour(t *testing.T) {
	forceColour(t)
	a := layoutApp(160, 45)
	layoutSceneNamed(t, "buckets-denied").setup(&a)
	for _, line := range strings.Split(a.View(), "\n") {
		if strings.Contains(ansi.Strip(line), "Open a bucket") {
			if !strings.Contains(line, accentStyle.Render("╭")) && !strings.Contains(line, ctaBorderStyle.Render("╭─┤ ")) {
				t.Fatalf("call-to-action border is not the accent: %q", line)
			}
			return
		}
	}
	t.Fatal("no call to action")
}

func TestInfoPanelShowsOnlyWithSomethingToDescribe(t *testing.T) {
	a := layoutApp(160, 45)
	layoutSceneNamed(t, "buckets-list").setup(&a)
	if !hasInfoPanel(a.View()) {
		t.Fatal("buckets-list at 160 hides the Info panel")
	}
	a = layoutApp(160, 45)
	layoutSceneNamed(t, "files-list-denied").setup(&a)
	if hasInfoPanel(a.View()) {
		t.Fatalf("a denied folder listing shows the Info panel:\n%s", ansi.Strip(a.View()))
	}
	// An empty folder still describes the folder.
	a = layoutApp(160, 45)
	layoutSceneNamed(t, "empty-folder").setup(&a)
	if !hasInfoPanel(a.View()) {
		t.Fatal("an empty folder lost its Info panel")
	}
}
