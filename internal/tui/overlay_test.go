package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/awstest"
)

// The overlay titles, as drawn.
const (
	failureTitle  = "Deletion stopped partway"
	quitTitle     = "Cancel task and quit?"
	commandsTitle = "Commands — "
	profilesTitle = "Switch profile"
	detailsTitle  = "WHAT HAPPENED"
)

// overlayCases open each overlay the App draws, the way a user gets there
// where a key opens it.
var overlayCases = []struct {
	name  string
	title string // what is drawn on top once it is open
	open  func(t *testing.T, a *App)
}{
	{"none", "", func(*testing.T, *App) {}},
	{"failure popup", failureTitle, func(_ *testing.T, a *App) { openFailure(a, overlayFailure()) }},
	{"quit prompt", quitTitle, func(_ *testing.T, a *App) { openQuitPrompt(a) }},
	{"commands", commandsTitle, func(t *testing.T, a *App) {
		step(a, key("?"))
		if commandsOf(*a) == nil {
			t.Fatal("? did not open Commands")
		}
	}},
	{"profiles", profilesTitle, func(t *testing.T, a *App) {
		a.listProfiles = func() ([]string, error) { return []string{"dev-profile"}, nil }
		step(a, key("p"))
		if profilesOf(*a) == nil {
			t.Fatal("p did not open the profile dialog")
		}
	}},
	{"screen details", detailsTitle, func(t *testing.T, a *App) {
		a.buckets.errs.set(errDelete, awstest.Denied("S3", "DeleteObject", "s3:DeleteObject"))
		step(a, key("!"))
		if !detailsOpen(*a) {
			t.Fatal("! did not open the screen's error details")
		}
	}},
	{"failure details", detailsTitle, func(t *testing.T, a *App) {
		openFailure(a, overlayFailure())
		step(a, key("!"))
		if !detailsOpen(*a) {
			t.Fatal("! did not open the popup's details")
		}
	}},
	{"profile details", detailsTitle, func(t *testing.T, a *App) {
		openProfileDialog(a, &profileDialog{names: []string{"dev-profile"}, current: "dev-profile", ident: map[string]profileOutcome{},
			err: awstest.Denied("STS", "GetCallerIdentity", "sts:GetCallerIdentity")})
		step(a, key("!"))
		if !detailsOpen(*a) {
			t.Fatal("! did not open the profile dialog's details")
		}
	}},
}

func overlayFailure() *failurePopup {
	return &failurePopup{title: failureTitle, err: awstest.Denied("S3", "DeleteObjects", "s3:DeleteObject"), lines: []string{"Done: x"}}
}

// overlayApp is the Files screen with overlay open; busy starts a bulk
// delete after it opened, whose cancel sets *cancelled.
func overlayApp(t *testing.T, overlay string, busy bool, cancelled *bool) App {
	t.Helper()
	a := layoutApp(100, 30)
	for _, c := range overlayCases {
		if c.name == overlay {
			c.open(t, &a)
		}
	}
	if busy {
		a.buckets.bulkDelete.task = task{running: true, id: 9, cancel: func() { *cancelled = true }}
	}
	return a
}

// quits reports whether cmd quits the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// drawn reports whether title is drawn.
func drawn(a App, title string) bool {
	return title != "" && strings.Contains(ansi.Strip(a.View()), title)
}

// Ctrl+C with each overlay open: it passes through the popup, Commands,
// the profile dialog and any details opened from a dialog, to cancel the
// running task or quit; the quit prompt takes it as "stay"; the screen's
// error details keep it unless a task is running.
func TestCtrlCWithEachOverlay(t *testing.T) {
	for _, tc := range []struct {
		overlay   string
		busy      bool
		quit      bool
		cancel    bool
		stillOpen bool // the overlay is still drawn afterwards
	}{
		{"none", false, true, false, false},
		{"failure popup", false, true, false, true},
		{"quit prompt", false, false, false, false},
		{"commands", false, true, false, true},
		{"profiles", false, true, false, true},
		{"screen details", false, false, false, true},
		{"failure details", false, true, false, true},
		{"profile details", false, true, false, true},

		{"none", true, false, true, false},
		{"failure popup", true, false, true, true},
		{"quit prompt", true, false, false, false},
		{"commands", true, false, true, true},
		{"profiles", true, false, true, true},
		{"screen details", true, false, true, true},
		{"failure details", true, false, true, true},
		{"profile details", true, false, true, true},
	} {
		name := tc.overlay
		if tc.busy {
			name += "/busy"
		}
		t.Run(name, func(t *testing.T) {
			cancelled := false
			a := overlayApp(t, tc.overlay, tc.busy, &cancelled)
			title := titleOf(tc.overlay)
			if title != "" && !drawn(a, title) {
				t.Fatalf("%s not drawn:\n%s", tc.overlay, ansi.Strip(a.View()))
			}
			cmd := step(&a, key("ctrl+c"))
			if got := quits(cmd); got != tc.quit {
				t.Errorf("quit = %v, want %v", got, tc.quit)
			}
			if cancelled != tc.cancel {
				t.Errorf("cancel = %v, want %v", cancelled, tc.cancel)
			}
			if got := drawn(a, title); title != "" && got != tc.stillOpen {
				t.Errorf("%s drawn = %v, want %v:\n%s", tc.overlay, got, tc.stillOpen, ansi.Strip(a.View()))
			}
		})
	}
}

// q with each overlay open: dialogs close on it, the popup ignores it, and
// while a task runs it asks to quit only where no dialog takes it.
func TestQWithEachOverlay(t *testing.T) {
	for _, tc := range []struct {
		overlay   string
		busy      bool
		quit      bool
		prompt    bool // the quit prompt is drawn afterwards
		stillOpen bool
	}{
		{"none", false, true, false, false},
		{"failure popup", false, false, false, true},
		{"quit prompt", false, false, false, false},
		{"commands", false, false, false, false},
		{"profiles", false, false, false, false},
		{"screen details", false, false, false, false},
		{"failure details", false, false, false, false},
		{"profile details", false, false, false, false},

		{"none", true, false, true, false},
		{"failure popup", true, false, false, true},
		{"quit prompt", true, false, false, false},
		{"commands", true, false, false, false},
		{"profiles", true, false, false, false},
		{"screen details", true, false, true, true},
		{"failure details", true, false, false, false},
		{"profile details", true, false, false, false},
	} {
		name := tc.overlay
		if tc.busy {
			name += "/busy"
		}
		t.Run(name, func(t *testing.T) {
			cancelled := false
			a := overlayApp(t, tc.overlay, tc.busy, &cancelled)
			title := titleOf(tc.overlay)
			cmd := step(&a, key("q"))
			if got := quits(cmd); got != tc.quit {
				t.Errorf("quit = %v, want %v", got, tc.quit)
			}
			if cancelled {
				t.Error("q cancelled the task")
			}
			if got := drawn(a, quitTitle); got != tc.prompt {
				t.Errorf("quit prompt drawn = %v, want %v:\n%s", got, tc.prompt, ansi.Strip(a.View()))
			}
			if got := drawn(a, title); title != "" && title != quitTitle && got != tc.stillOpen {
				t.Errorf("%s drawn = %v, want %v:\n%s", tc.overlay, got, tc.stillOpen, ansi.Strip(a.View()))
			}
		})
	}
}

// A dialog's details close back to the dialog, and the screen's details
// stay under a quit prompt opened over them.
func TestDetailsCloseBackToWhatWasUnder(t *testing.T) {
	for _, tc := range []struct{ overlay, under string }{
		{"failure details", failureTitle},
		{"profile details", profilesTitle},
	} {
		cancelled := false
		a := overlayApp(t, tc.overlay, false, &cancelled)
		step(&a, key("esc"))
		if detailsOpen(a) || !drawn(a, tc.under) {
			t.Fatalf("%s: Esc did not return to %q:\n%s", tc.overlay, tc.under, ansi.Strip(a.View()))
		}
	}

	cancelled := false
	a := overlayApp(t, "screen details", true, &cancelled)
	step(&a, key("q"))
	if !quitPromptOpen(a) || !drawn(a, quitTitle) {
		t.Fatal("q during a task did not ask to quit over the details")
	}
	step(&a, key("n"))
	if quitPromptOpen(a) || !detailsOpen(a) {
		t.Fatalf("staying did not return to the details:\n%s", ansi.Strip(a.View()))
	}
}

// A failure popup that opens over another overlay is the only overlay
// drawn and takes the keys; once dismissed, the one under it is back.
func TestFailurePopupOverEachOverlay(t *testing.T) {
	for _, overlay := range []string{"quit prompt", "commands", "profiles", "screen details", "profile details"} {
		t.Run(overlay, func(t *testing.T) {
			cancelled := false
			a := overlayApp(t, overlay, false, &cancelled)
			under := titleOf(overlay)
			openFailure(&a, overlayFailure())
			if !drawn(a, failureTitle) {
				t.Fatalf("popup not drawn:\n%s", ansi.Strip(a.View()))
			}
			if under != detailsTitle && drawn(a, under) {
				t.Fatalf("%s drawn with the popup:\n%s", overlay, ansi.Strip(a.View()))
			}
			for _, k := range []string{"y", "esc", "down", "?"} {
				step(&a, key(k))
			}
			if !drawn(a, failureTitle) || cancelled {
				t.Fatal("a key reached what is under the popup")
			}
			step(&a, key("enter"))
			if drawn(a, failureTitle) || !drawn(a, under) {
				t.Fatalf("%s not back after the popup:\n%s", overlay, ansi.Strip(a.View()))
			}
		})
	}
}

func titleOf(overlay string) string {
	for _, c := range overlayCases {
		if c.name == overlay {
			return c.title
		}
	}
	return ""
}

// p opens the profile dialog only when nothing is running and the screen
// has commands: never during a change, a transfer, a bulk delete or on the
// new credentials.
func TestProfileSwitchBlocked(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(a *App)
		allowed bool
	}{
		{"idle", func(*App) {}, true},
		{"users list", func(a *App) { usersListScene(a) }, true},
		{"bucket change", func(a *App) { a.buckets.mutation = task{running: true, id: 3} }, false},
		{"users change", func(a *App) { usersListScene(a); a.users.mutation = task{running: true, id: 3} }, false},
		{"users change seen from buckets", func(a *App) { a.users.mutation = task{running: true, id: 3} }, false},
		{"transfer", func(a *App) { progressScene(a, 1024) }, false},
		{"bulk delete", func(a *App) { a.buckets.bulkDelete.task = task{running: true, id: 9} }, false},
		{"credentials", func(a *App) { credentialsScene(a) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			a.listProfiles = func() ([]string, error) { return []string{"dev-profile"}, nil }
			tc.setup(&a)
			step(&a, key("p"))
			if got := profilesOf(a) != nil; got != tc.allowed {
				t.Fatalf("profile dialog open = %v, want %v", got, tc.allowed)
			}
		})
	}
}

// ? lists the visible screen's commands, and a command chosen there runs
// on that screen.
func TestCommandsActOnTheVisibleScreen(t *testing.T) {
	for _, tc := range []struct {
		name     string
		setup    func(a *App)
		screen   screenID
		filtered func(a App) bool
	}{
		{"files", func(*App) {}, screenIDFiles, func(a App) bool { return a.buckets.filterActive && !a.users.list.filter.active }},
		{"users", usersListScene, screenIDUsers, func(a App) bool { return a.users.list.filter.active && !a.buckets.filterActive }},
		{"bucket list", setupBucketsList, screenIDBuckets, func(a App) bool { return a.buckets.filterActive && !a.users.list.filter.active }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := layoutApp(100, 30)
			tc.setup(&a)
			step(&a, key("?"))
			c := commandsOf(a)
			if c == nil || c.screen != tc.screen {
				t.Fatalf("Commands for the wrong screen: %+v", c)
			}
			for i := 0; c.items[c.cursor].press != "/"; i++ {
				if i > len(c.items) {
					t.Fatal("no Filter row")
				}
				step(&a, key("down"))
			}
			step(&a, key("enter"))
			if commandsOf(a) != nil || !tc.filtered(a) {
				t.Fatal("Filter did not run on the visible screen")
			}
		})
	}
}

// y on the quit prompt cancels the task and quits once it has stopped,
// unless new credentials are still unsaved.
func TestQuitAfterCancelWaitsForUnsavedCredentials(t *testing.T) {
	for _, creds := range []bool{false, true} {
		cancelled := false
		a := layoutApp(100, 30)
		if creds {
			credentialsScene(&a)
		}
		a.buckets.bulkDelete.task = task{running: true, id: 9, cancel: func() { cancelled = true }}
		step(&a, key("q"))
		if cmd := step(&a, key("y")); quits(cmd) || !cancelled {
			t.Fatalf("y: quit %v, cancelled %v", quits(cmd), cancelled)
		}
		cmd := step(&a, bucketErrorMsg{err: context.Canceled, kind: errDelete, task: 9})
		if quits(cmd) == creds {
			t.Fatalf("creds %v: quit %v after the task stopped", creds, quits(cmd))
		}
		if creds && !strings.Contains(ansi.Strip(a.View()), "Save the new credentials before quitting.") {
			t.Fatalf("no reminder to save:\n%s", ansi.Strip(a.View()))
		}
	}
}
