package tui

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

type panicModel struct{}

func (panicModel) Init() tea.Cmd                         { return nil }
func (m panicModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (panicModel) View() string                          { return panicView() }

func panicView() string { panic("view broke") }

// A panic in View reaches the saved stderr with its stack once Bubble Tea
// has restored the terminal: Bubble Tea's own report goes to os.Stderr,
// which is the null device while the TUI runs. Review of #112.
func TestPanicStackReachesSavedStderr(t *testing.T) {
	var stderr bytes.Buffer
	guard := &panicGuard{model: panicModel{}}
	p := tea.NewProgram(guard, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	err := runGuarded(p, guard, &stderr)
	if !errors.Is(err, tea.ErrProgramPanic) {
		t.Fatalf("Run returned %v", err)
	}
	out := stderr.String()
	for _, want := range []string{"view broke", "panicView"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
}
