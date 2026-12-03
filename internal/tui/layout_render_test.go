package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

var layoutSizes = [][2]int{{70, 20}, {100, 30}, {120, 35}, {160, 45}}

// bannedPhrases appear in no frame, in any case: the TUI suggests no CLI
// flags or commands, and no check result reads "not checked yet".
var bannedPhrases = []string{"--bucket", "--profile", "--region", "s3m --", "s3m access", "s3m <", "not checked yet"}

// assertNoBannedPhrases fails if plain holds a banned phrase. "your s3m
// access policy" names the policy, not a command.
func assertNoBannedPhrases(t *testing.T, plain string) {
	t.Helper()
	lower := strings.ReplaceAll(strings.ToLower(plain), "s3m access policy", "")
	for _, banned := range bannedPhrases {
		if strings.Contains(lower, banned) {
			t.Fatalf("frame says %q:\n%s", banned, plain)
		}
	}
}

// Every frame fills the terminal exactly, with the key hints on the last
// line, and shows no raw identifier or banned phrase.
func TestLayoutScenesFillTheTerminal(t *testing.T) {
	dir := os.Getenv("S3M_LAYOUT_RENDERS")
	for _, size := range append(layoutSizes, [2]int{60, 12}) {
		for _, scene := range layoutScenes {
			t.Run(fmt.Sprintf("%dx%d/%s", size[0], size[1], scene.name), func(t *testing.T) {
				a := layoutApp(size[0], size[1])
				scene.setup(&a)
				view := a.View()
				assertFixtureBounds(t, view, size[0], size[1])
				lines := strings.Split(ansi.Strip(view), "\n")
				if len(lines) != size[1] {
					t.Fatalf("frame has %d lines, want %d", len(lines), size[1])
				}
				if !strings.HasPrefix(lines[0], "s3m") || !strings.Contains(lines[0], "demo-uploader") {
					t.Fatalf("top bar: %q", lines[0])
				}
				if !strings.Contains(lines[len(lines)-1], "╰") {
					t.Fatalf("last line is not a bottom border: %q", lines[len(lines)-1])
				}
				assertNoBannedPhrases(t, ansi.Strip(view))
				// Identifiers appear only in the on-request details view.
				if !strings.HasPrefix(scene.name, "error-details-") {
					assertNoRawIdentifiers(t, strings.ReplaceAll(ansi.Strip(view), "000000000000", ""))
				}
				if dir != "" {
					name := fmt.Sprintf("%s-%dx%d.txt", scene.name, size[0], size[1])
					if err := os.WriteFile(filepath.Join(dir, name), []byte(ansi.Strip(view)+"\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			})
		}
	}
}

// The coloured renders, for reviewing styles: written only with
// S3M_LAYOUT_RENDERS set.
func TestLayoutANSIRenders(t *testing.T) {
	dir := os.Getenv("S3M_LAYOUT_RENDERS")
	if dir == "" {
		t.Skip("S3M_LAYOUT_RENDERS not set")
	}
	var bars []string
	for _, s := range []accessSummary{
		{"Read + Write", toneGood}, {"Read + Write (no delete)", toneGood}, {"Read (no upload)", toneReadOnly},
		{"Read + Write (no upload)", toneWarn}, {"not permitted", toneWarn}, {"checking…", toneDim},
		{"12 buckets · admin", toneDim}, {"1 bucket · no admin", toneDim}, {"can't list buckets", toneWarn}, {},
	} {
		bars = append(bars, ansi.Strip(topBarLine(true, "demo-uploader", s, "dev-profile", 100)), ansi.Strip(topBarLine(false, "demo-uploader", s, "dev-profile", 60)))
	}
	if err := os.WriteFile(filepath.Join(dir, "topbar-levels.txt"), []byte(strings.Join(bars, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	withColorProfile(t, termenv.TrueColor)
	for _, name := range []string{"files", "files-marked", "popup-share", "popup-new-user-2"} {
		a := sceneApp(t, name, 100, 30)
		if err := os.WriteFile(filepath.Join(dir, name+"-100x30.ansi"), []byte(a.View()+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
