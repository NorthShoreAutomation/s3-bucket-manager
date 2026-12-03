package tui

import tea "github.com/charmbracelet/bubbletea"

// Keys are handled in this order, top down:
//
//  1. the overlays, top first: each takes the key or passes it on (most
//     pass Ctrl+C), and the details key opens the error an overlay shows;
//  2. Ctrl+C and q while a task runs: cancel, or ask before quitting;
//  3. the app keys (q, ?, p, U, b) unless a text field or the screen's
//     error details take typed keys;
//  4. the screen's error details, or the details key opening them;
//  5. the visible screen.

// handleKey applies steps 1 to 3. done is false when k goes on to the
// screen.
func (a App) handleKey(k tea.KeyMsg) (_ App, _ tea.Cmd, done bool) {
	// Keys go to the overlays first, top down.
	if o := a.overlayFor(k); o != nil {
		if err := o.shownError(); err != nil && isDetailsKey(k.String(), "!") {
			a.openDetails(err, false)
			return a, nil, true
		}
		cmd := o.update(&a, k)
		return a, cmd, true
	}
	if k.String() == "ctrl+c" && a.operationActive() {
		cmd := a.cancelOperation()
		return a, cmd, true
	}
	if k.String() == "q" && a.operationActive() {
		a.open(quitPrompt{})
		return a, nil, true
	}
	if !a.isTextInputActive() {
		switch k.String() {
		case "q", "ctrl+c":
			return a, tea.Quit, true
		case "?":
			// ? lists the commands of the current screen.
			if id := a.currentScreenID(); id != screenNone {
				bucket, prefix := a.scope()
				c := newCommandsPanel(id, a.commandsRow(id), a.access, bucket, prefix)
				if a.visibleError() != nil {
					c.addErrorDetails()
				}
				a.open(c)
			}
			return a, nil, true
		case "p":
			if a.operationActive() || a.currentScreenID() == screenNone {
				break
			}
			cmd := a.openProfiles()
			return a, cmd, true
		case "U":
			a.screen = screenUsers
			cmd := a.users.show()
			return a, cmd, true
		case "b":
			a.screen = screenBuckets
			return a, nil, true
		}
	}
	return a, nil, false
}

// updateDetails gives k to the screen's open error details, or opens them
// when k is the screen's details key. It reports whether k was theirs.
func (a *App) updateDetails(k tea.KeyMsg) bool {
	if a.details != nil {
		if a.details.handleKey(k) {
			a.details = nil
		}
		return true
	}
	var err error
	if a.usersScreen() {
		err = a.users.detailsFor(k)
	} else {
		err = a.buckets.detailsFor(k)
	}
	if err == nil {
		return false
	}
	a.openDetails(err, true)
	return true
}
