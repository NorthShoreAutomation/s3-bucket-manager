package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/dcorbell/s3m/internal/model"
)

// forceColour renders with true colour for the test.
func forceColour(t *testing.T) {
	t.Helper()
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

func TestEachDotHasOneMeaning(t *testing.T) {
	forceColour(t)
	if ansi.Strip(stateDot(dotPublic)) != "◉" || ansi.Strip(stateDot(dotInactive)) != "○" {
		t.Fatal("public is ◉ and inactive is ○")
	}
	if stateDot(dotPublic) == stateDot(dotBad) || stateDot(dotBad) == stateDot(dotGood) {
		t.Fatal("public, not permitted and allowed must look different")
	}
	if strings.TrimSpace(ansi.Strip(stateDot(dotPending))) != "" || strings.TrimSpace(ansi.Strip(stateDot(dotUnknown))) != "" {
		t.Fatal("pending and unknown have no dot; their text says so")
	}

	// A public prefix is amber ◉ Public, never a red dot.
	a := layoutApp(100, 30)
	a.buckets.items[0].policyKnown = true
	a.buckets.prefixes[1].isPublic = true
	a.buckets.clearError("users")
	a.buckets.bucketUsers = []bucketUserItem{{"demo-uploader", model.PermReadWrite}}
	step(&a, key("tab"))
	view := a.View()
	for _, line := range strings.Split(view, "\n") {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "public/") && !strings.Contains(plain, "▸") {
			if !strings.Contains(plain, "◉ public/") || !strings.Contains(plain, "Public") || strings.Contains(line, stateDot(dotBad)) {
				t.Fatalf("public row: %q", plain)
			}
		}
	}

	// An inactive key is grey ○ Inactive.
	a = layoutApp(100, 30)
	layoutSceneNamed(t, "user-keys").setup(&a)
	if !strings.Contains(ansi.Strip(a.View()), "○ Inactive") {
		t.Fatalf("inactive key:\n%s", ansi.Strip(a.View()))
	}
}

func TestCommandsPanelEndsWithALegend(t *testing.T) {
	a := layoutApp(100, 30)
	step(&a, key("?"))
	if !strings.Contains(ansi.Strip(a.View()), "● allowed  ● not permitted  ◉ public  ○ inactive") {
		t.Fatalf("no legend:\n%s", ansi.Strip(a.View()))
	}
}

func TestNarrowInfoPanelShowsAWordByEachDot(t *testing.T) {
	a := layoutApp(160, 45)
	populateRecord(&a)
	info := strings.Join(accessRowLines(a.buckets.accessRows("demo-media-archive", "clients/acme/"), 34), "\n")
	plain := ansi.Strip(info)
	for _, want := range []string{"List files             yes", "Upload                 no", "Share link             ?"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("narrow access rows missing %q:\n%s", want, plain)
		}
	}
}

func layoutSceneNamed(t *testing.T, name string) layoutScene {
	t.Helper()
	for _, s := range layoutScenes {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("no scene %q", name)
	return layoutScene{}
}
