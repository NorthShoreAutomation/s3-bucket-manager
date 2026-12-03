package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// hasInfoPanel reports whether a frame shows the Info panel.
func hasInfoPanel(view string) bool { return strings.Contains(ansi.Strip(view), "┤ Info ├") }

func TestNothingToListShowsTheCallToActionWithoutInfo(t *testing.T) {
	for _, name := range []string{"buckets-denied", "buckets-denied-fallback-empty"} {
		for _, size := range [][2]int{{100, 30}, {160, 45}} {
			a := sceneApp(t, name, size[0], size[1])
			view := ansi.Strip(a.View())
			if hasInfoPanel(view) {
				t.Fatalf("%s at %d: Info panel with nothing to describe:\n%s", name, size[0], view)
			}
			for _, want := range []string{"Open a bucket", "Press  o  to open a bucket by name", "! details"} {
				if !strings.Contains(view, want) {
					t.Fatalf("%s at %d missing %q:\n%s", name, size[0], want, view)
				}
			}
			for _, banned := range []string{"e.g.", "switch profile"} {
				if strings.Contains(view, banned) {
					t.Fatalf("%s at %d: the call to action holds only the open action, found %q:\n%s", name, size[0], banned, view)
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

func TestBangOpensDetailsForTheListBucketsDenial(t *testing.T) {
	a := sceneApp(t, "buckets-denied", 100, 30)
	step(&a, key("!"))
	view := ansi.Strip(a.View())
	if !strings.Contains(view, "Error details") || !strings.Contains(view, "ListBuckets") {
		t.Fatalf("! did not open details for the denied bucket list:\n%s", view)
	}
}

func TestCallToActionUsesTheAccentNotTheErrorColour(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	a := sceneApp(t, "buckets-denied", 160, 45)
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
	a := sceneApp(t, "buckets-list", 160, 45)
	if !hasInfoPanel(a.View()) {
		t.Fatal("buckets-list at 160 hides the Info panel")
	}
	a = sceneApp(t, "files-list-denied", 160, 45)
	if hasInfoPanel(a.View()) {
		t.Fatalf("a denied folder listing shows the Info panel:\n%s", ansi.Strip(a.View()))
	}
	// An empty folder still describes the folder.
	a = sceneApp(t, "empty-folder", 160, 45)
	if !hasInfoPanel(a.View()) {
		t.Fatal("an empty folder lost its Info panel")
	}
}

func TestCallToActionFitsShortTerminals(t *testing.T) {
	for _, size := range [][2]int{{60, 12}, {70, 20}, {100, 30}} {
		a := sceneApp(t, "buckets-denied", size[0], size[1])
		view := ansi.Strip(a.View())
		if !strings.Contains(view, "Press  o  to open a bucket by name") || strings.Count(view, "╰") < 3 {
			t.Fatalf("call to action cut off at %dx%d:\n%s", size[0], size[1], view)
		}
		if !strings.Contains(view, "! details") {
			t.Fatalf("notice lost its details hint at %dx%d:\n%s", size[0], size[1], view)
		}
	}
}
