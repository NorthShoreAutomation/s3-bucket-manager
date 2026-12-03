package tui

// Helpers that read and open the App's overlays, so tests do not depend on
// how App stores them.

// failureOf is the open failure popup, or nil.
func failureOf(a App) *failurePopup { return a.popup }

// commandsOf is the open Commands panel, or nil.
func commandsOf(a App) *commandsPanel { return a.commands }

// profilesOf is the open Switch profile dialog, or nil.
func profilesOf(a App) *profileDialog { return a.profiles }

// quitPromptOpen reports whether the quit prompt is open.
func quitPromptOpen(a App) bool { return a.quitPrompt }

// openFailure opens p over whatever is open.
func openFailure(a *App, p *failurePopup) { a.popup = p }

// openProfileDialog opens d.
func openProfileDialog(a *App, d *profileDialog) { a.profiles = d }

// openQuitPrompt opens the quit prompt.
func openQuitPrompt(a *App) { a.quitPrompt = true }

// showErrorDetails opens the details of err over what is drawn: the failure
// popup, the profile dialog, or the visible screen.
func showErrorDetails(a *App, err error) {
	switch {
	case a.popup != nil:
		a.popup.details = newErrorDetails(err)
	case a.profiles != nil:
		a.profiles.details = newErrorDetails(err)
	case a.usersScreen():
		a.users.errView = newErrorDetails(err)
	default:
		a.buckets.openErrorDetails(err)
	}
}
