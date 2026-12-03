package tui

import tea "github.com/charmbracelet/bubbletea"

// sessionMsg is a command result tagged with the session (client) that
// started the command. A profile switch starts a new session; results from
// the old one are dropped in App.Update.
type sessionMsg struct {
	session uint64
	msg     tea.Msg
}

// stampCmd tags cmd's result with session. Batches are stamped command by
// command, and tea.QuitMsg passes through so the program still quits.
func stampCmd(session uint64, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		switch msg := cmd().(type) {
		case nil:
			return nil
		case tea.QuitMsg:
			return msg
		case tea.BatchMsg:
			out := make(tea.BatchMsg, 0, len(msg))
			for _, c := range msg {
				out = append(out, stampCmd(session, c))
			}
			return out
		case sessionMsg:
			return msg
		default:
			return sessionMsg{session: session, msg: msg}
		}
	}
}
