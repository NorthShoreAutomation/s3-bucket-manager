package tui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

// overlay is a dialog App draws over the screen: the quit prompt, the
// Commands panel, the profile dialog, the failure popup, or the details of
// the error one of them shows.
//
// Overlays stack. Only the failure popup opens over another dialog (it
// comes with a result, not a key), and error details over the dialog
// whose error they explain; closing one shows the one under it again.
// Only the top overlay is drawn.
type overlay interface {
	// passes reports whether k goes on to what is under the overlay.
	passes(a App, k tea.KeyMsg) bool
	// shownError is the error the details key opens on the overlay, or nil.
	shownError() error
	// update handles k. An overlay closes itself with a.close.
	update(a *App, k tea.KeyMsg) tea.Cmd
	// render draws the overlay over base, the screen width by height.
	render(base string, width, height int) string
}

// open puts o on top of the overlays.
func (a *App) open(o overlay) {
	a.overlays = append(slices.Clone(a.overlays), o)
}

// close takes o off the overlays, wherever it is.
func (a *App) close(o overlay) {
	a.overlays = slices.DeleteFunc(slices.Clone(a.overlays), func(x overlay) bool { return x == o })
}

// topOverlay is the overlay drawn, or nil.
func (a App) topOverlay() overlay {
	if len(a.overlays) == 0 {
		return nil
	}
	return a.overlays[len(a.overlays)-1]
}

// openDetails shows the details of err: over the dialog that shows it, or
// over the screen.
func (a *App) openDetails(err error, onScreen bool) {
	if onScreen {
		a.details = newErrorDetails(err)
		return
	}
	a.open(newErrorDetails(err))
}

// overlayFor is the overlay that takes k: the top one that does not pass
// it on, or nil when k goes to the app and the screen.
func (a App) overlayFor(k tea.KeyMsg) overlay {
	for i := len(a.overlays) - 1; i >= 0; i-- {
		if o := a.overlays[i]; !o.passes(a, k) {
			return o
		}
	}
	return nil
}

// overlayOf is the open overlay of type T, if any.
func overlayOf[T overlay](a App) (T, bool) {
	for _, o := range a.overlays {
		if t, ok := o.(T); ok {
			return t, true
		}
	}
	var zero T
	return zero, false
}

// --- Quit prompt ---

// quitPrompt asks before q cancels the running task and quits.
type quitPrompt struct{}

func (quitPrompt) passes(App, tea.KeyMsg) bool { return false }
func (quitPrompt) shownError() error           { return nil }

// update cancels and quits on y; any other key stays.
func (q quitPrompt) update(a *App, k tea.KeyMsg) tea.Cmd {
	a.close(q)
	if k.String() != "y" {
		return nil
	}
	a.buckets.quitAfterCancel = true
	return a.cancelOperation()
}

func (quitPrompt) render(base string, width, height int) string {
	return popupFrame{title: "Cancel task and quit?", size: popupMedium, body: "Completed changes will remain. Stay to continue monitoring.",
		hints: []keyHint{{"y", "cancel and quit"}, {"any other key", "stay"}}, keepLast: true, cursor: -1, fit: true}.render(base, width, height)
}

// --- Commands ---

func (c *commandsPanel) passes(_ App, k tea.KeyMsg) bool { return k.String() == "ctrl+c" }
func (c *commandsPanel) shownError() error               { return nil }

// update moves the cursor, or closes the panel and runs the chosen
// command on the screen as if its key were pressed.
func (c *commandsPanel) update(a *App, k tea.KeyMsg) tea.Cmd {
	run, open, denied := c.choose(k)
	if !open {
		a.close(c)
	}
	if denied != "" {
		a.setStatus(denied)
		return nil
	}
	if run != nil {
		next, cmd := a.handle(keyMsgFor(run.press))
		*a = next.(App)
		return cmd
	}
	return nil
}

// --- Profile dialog ---

func (d *profileDialog) passes(_ App, k tea.KeyMsg) bool { return k.String() == "ctrl+c" }

// shownError is the last switch failure, except while signing in, when
// keys other than Esc wait.
func (d *profileDialog) shownError() error {
	if d.switching != "" {
		return nil
	}
	return d.err
}

func (d *profileDialog) update(a *App, k tea.KeyMsg) tea.Cmd {
	next, cmd := a.updateProfiles(d, k)
	*a = next
	return cmd
}

// --- Failure popup ---

// passes lets Ctrl+C through: the popup blocks every other key.
func (p *failurePopup) passes(_ App, k tea.KeyMsg) bool { return k.String() == "ctrl+c" }
func (p *failurePopup) shownError() error               { return p.err }

// --- Error details ---

// Details opened from a dialog let Ctrl+C through, as the dialog does.
// The screen's details are not an overlay: see App.details.
func (v *errorDetailsView) passes(_ App, k tea.KeyMsg) bool { return k.String() == "ctrl+c" }
func (v *errorDetailsView) shownError() error               { return nil }

func (v *errorDetailsView) update(a *App, k tea.KeyMsg) tea.Cmd {
	if v.handleKey(k) {
		a.close(v)
	}
	return nil
}
