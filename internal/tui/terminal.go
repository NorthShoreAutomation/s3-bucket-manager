package tui

import (
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// detachTerminal keeps credential_process helpers off the terminal while
// the TUI owns it in raw mode (see awsClient.DetachCredentialProcesses):
// a helper that prompts would fight Bubble Tea for keystrokes or hang.
// It returns the program options that read input from the terminal, as
// Bubble Tea's default would: stdin when it is a terminal, else /dev/tty.
// On Windows nothing is detached and there are no options: Bubble Tea's
// default input is kept, so window resizes still arrive.
func detachTerminal() (input []tea.ProgramOption, restore func(), err error) {
	terminal, restore, err := awsClient.DetachCredentialProcesses()
	if err != nil {
		return nil, nil, err
	}
	switch {
	case terminal == nil:
		return nil, restore, nil
	case term.IsTerminal(terminal.Fd()):
		return []tea.ProgramOption{tea.WithInput(terminal)}, restore, nil
	}
	return []tea.ProgramOption{tea.WithInputTTY()}, restore, nil
}
