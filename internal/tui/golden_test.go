package tui

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// update rewrites the golden files: go test ./internal/tui -run TestLayoutGolden -update
var update = flag.Bool("update", false, "rewrite the golden files under testdata")

// goldenSize is the one terminal size the layout snapshots are taken at.
var goldenSize = [2]int{100, 30}

// Every scene renders exactly as its snapshot in testdata/layout, as plain
// text. A renderer change that moves padding, wrapping or a hint line shows
// up here as a diff; rerun with -update after checking it is intended.
func TestLayoutGolden(t *testing.T) {
	seen := map[string]bool{}
	for _, scene := range layoutScenes {
		if seen[scene.name] {
			t.Fatalf("two scenes named %q", scene.name)
		}
		seen[scene.name] = true
		t.Run(scene.name, func(t *testing.T) {
			a := layoutApp(goldenSize[0], goldenSize[1])
			scene.setup(&a)
			assertGolden(t, filepath.Join("testdata", "layout", scene.name+".golden"), ansi.Strip(a.View())+"\n")
		})
	}
	if *update {
		return
	}
	// A golden file without a scene is stale. -update only writes, so it
	// returns above and leaves stale files for a person to delete.
	files, err := filepath.Glob(filepath.Join("testdata", "layout", "*.golden"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if name := strings.TrimSuffix(filepath.Base(f), ".golden"); !seen[name] {
			t.Errorf("%s has no scene; delete it (-update never deletes goldens)", f)
		}
	}
}

// assertGolden compares got with the file at path, or rewrites the file
// with -update.
func assertGolden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./internal/tui -run %s -update to create it)", err, t.Name())
	}
	if string(want) != got {
		t.Errorf("render differs from %s (- want, + got; | marks the line end):\n%s\nIf the change is intended, rerun with -update.", path, lineDiff(string(want), got))
	}
}

// lineDiff is a minimal line diff of want and got: unchanged lines are
// prefixed with two spaces, removed ones with "- " and added ones with "+ ".
// Each line ends with "|" so trailing spaces stay visible.
func lineDiff(want, got string) string {
	a, b := strings.Split(want, "\n"), strings.Split(got, "\n")
	// lcs[i][j] is the longest common subsequence of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var out strings.Builder
	line := func(prefix, s string) { fmt.Fprintf(&out, "%s%s|\n", prefix, s) }
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			line("  ", a[i])
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			line("- ", a[i])
			i++
		default:
			line("+ ", b[j])
			j++
		}
	}
	return out.String()
}

func TestLineDiffMarksChangedLines(t *testing.T) {
	got := lineDiff("a\nb\nc", "a\nB\nc ")
	want := "  a|\n- b|\n- c|\n+ B|\n+ c |\n"
	if got != want {
		t.Fatalf("diff:\n%s\nwant:\n%s", got, want)
	}
}
