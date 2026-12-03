package tui

// Helpers that read and open the App's overlays, so tests do not depend on
// how App stores them.

// failureOf is the open failure popup, or nil.
func failureOf(a App) *failurePopup { p, _ := overlayOf[*failurePopup](a); return p }

// commandsOf is the open Commands panel, or nil.
func commandsOf(a App) *commandsPanel { c, _ := overlayOf[*commandsPanel](a); return c }

// profilesOf is the open Switch profile dialog, or nil.
func profilesOf(a App) *profileDialog { d, _ := overlayOf[*profileDialog](a); return d }

// quitPromptOpen reports whether the quit prompt is open.
func quitPromptOpen(a App) bool { _, open := overlayOf[quitPrompt](a); return open }

// openFailure opens p over whatever is open.
func openFailure(a *App, p *failurePopup) { a.open(p) }

// openProfileDialog opens d.
func openProfileDialog(a *App, d *profileDialog) { a.open(d) }

// openQuitPrompt opens the quit prompt.
func openQuitPrompt(a *App) { a.open(quitPrompt{}) }

// showErrorDetails opens the details of err over what is drawn: the failure
// popup, the profile dialog, or the visible screen.
func showErrorDetails(a *App, err error) {
	a.openDetails(err, len(a.overlays) == 0)
}

// shownDetails is the error in the open error details, or nil.
func shownDetails(a App) error {
	if v, ok := a.topOverlay().(*errorDetailsView); ok {
		return v.err
	}
	if a.details != nil && a.topOverlay() == nil {
		return a.details.err
	}
	return nil
}
