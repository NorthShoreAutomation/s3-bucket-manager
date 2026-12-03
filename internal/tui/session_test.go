package tui

import tea "github.com/charmbracelet/bubbletea"

// unstamp returns the result inside a session stamp, for tests that inspect
// the messages App commands produce.
func unstamp(msg tea.Msg) tea.Msg {
	if s, ok := msg.(sessionMsg); ok {
		return s.msg
	}
	return msg
}
