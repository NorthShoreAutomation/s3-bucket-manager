package tui

import (
	"fmt"
	"testing"
)

// catchMissingHints makes a missing hint a recorded failure for the test.
func catchMissingHints(t *testing.T) *[]string {
	t.Helper()
	var misses []string
	old := missingHint
	missingHint = func(s screenID, row rowKind, press string) {
		misses = append(misses, fmt.Sprintf("%q on screen %d, row kind %d", press, s, row))
	}
	t.Cleanup(func() { missingHint = old })
	return &misses
}

// Every screen asks only for presses it has a hinted action for, on every
// row kind: each layout scene, with and without the ? panel, and the
// Access tab with the cursor on every row (bucket, user, folder).
// Review: 4785346412.
func TestEveryScreenAndRowHasItsHints(t *testing.T) {
	misses := catchMissingHints(t)
	for _, scene := range layoutScenes {
		a := layoutApp(goldenSize[0], goldenSize[1])
		scene.setup(&a)
		_ = a.View()
		step(&a, key("?"))
		_ = a.View()
		for _, m := range *misses {
			t.Errorf("%s: no hint for %s", scene.name, m)
		}
		*misses = nil
	}
	a := layoutApp(goldenSize[0], goldenSize[1])
	accessReadableScene(&a)
	seen := map[rowKind]bool{}
	for range len(a.buckets.open.users) + len(a.buckets.open.prefixes) + 1 {
		seen[a.buckets.cursorRowKind()] = true
		_ = a.View()
		step(&a, key("?"))
		_ = a.View()
		step(&a, key("esc"))
		step(&a, key("j"))
	}
	if !seen[userRow] || !seen[policyRow] {
		t.Fatalf("the walk missed a row kind: %v", seen)
	}
	for _, m := range *misses {
		t.Errorf("Access: no hint for %s", m)
	}
}

// A press with no hinted action degrades to the plain, ungated key when
// rendering, instead of crashing the TUI. Tests make it fail (TestMain).
func TestMissingHintDegradesToThePlainKey(t *testing.T) {
	misses := catchMissingHints(t)
	got := rowHint(screenIDFiles, anyRow, "no-such-press")
	if want := (gatedHint{keyHint{"no-such-press", ""}, capNone}); got != want {
		t.Fatalf("rowHint = %+v, want %+v", got, want)
	}
	if len(*misses) != 1 {
		t.Fatalf("misses = %v, want one", *misses)
	}
}

// The app's own missingHint (not the TestMain one) lets a missing hint
// draw: rendering never panics in the app. Review: round 3, item 4.
func TestAppMissingHintDoesNotPanic(t *testing.T) {
	old := missingHint
	missingHint = appMissingHint
	t.Cleanup(func() { missingHint = old })
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the app's missingHint panicked: %v", r)
		}
	}()
	if got := rowHint(screenIDFiles, anyRow, "no-such-press"); got.key != "no-such-press" {
		t.Fatalf("rowHint = %+v", got)
	}
}
