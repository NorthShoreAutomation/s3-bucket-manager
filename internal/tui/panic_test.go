package tui

import (
	"bytes"
	"context"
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

// cmdModel's Init returns cmd; it never panics itself.
type cmdModel struct{ cmd tea.Cmd }

func (m cmdModel) Init() tea.Cmd                           { return m.cmd }
func (m cmdModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (cmdModel) View() string                              { return "" }

func panicTask() taskResult { panic("task broke") }

func panicCmd() tea.Msg { panic("command broke") }

// noop is a first tea.Sequence step: a Sequence step is not wrapped by
// guardCmd, so the next one shows what the command guards itself.
func noop() tea.Msg { return nil }

func runPanicking(t *testing.T, m tea.Model) string {
	t.Helper()
	var stderr bytes.Buffer
	guard := &panicGuard{model: m}
	p := tea.NewProgram(guard, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	if err := runGuarded(p, guard, &stderr); !errors.Is(err, tea.ErrProgramPanic) {
		t.Fatalf("Run returned %v", err)
	}
	return stderr.String()
}

// A panic in a task's goroutine (withTask, where s3m's AWS and transfer
// work runs) reaches the saved stderr with its stack.
func TestTaskPanicStackReachesSavedStderr(t *testing.T) {
	out := runPanicking(t, cmdModel{cmd: tea.Sequence(noop, withTask(1, panicTask))})
	for _, want := range []string{"task broke", "panicTask"} {
		if !strings.Contains(out, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, out)
		}
	}
}

// A panic in a check's goroutine is recorded too.
func TestCheckPanicStackReachesSavedStderr(t *testing.T) {
	c := newChecker()
	defer c.stop()
	out := runPanicking(t, cmdModel{cmd: tea.Sequence(noop, c.run(func(context.Context) tea.Msg { return panicCmd() }))})
	if !strings.Contains(out, "panicCmd") {
		t.Fatalf("stderr lacks the stack:\n%s", out)
	}
}

// A panic s3m could not record (a tea.Sequence step is not wrapped) still
// leaves a line on the saved stderr.
func TestUnrecordedPanicIsReported(t *testing.T) {
	out := runPanicking(t, cmdModel{cmd: tea.Sequence(noop, panicCmd)})
	if !strings.Contains(out, "s3m crashed in a background task") {
		t.Fatalf("stderr: %q", out)
	}
}
