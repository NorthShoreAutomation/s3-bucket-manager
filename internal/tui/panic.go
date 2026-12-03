package tui

import (
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"sync"

	tea "github.com/charmbracelet/bubbletea"
)

// panicGuard records the stack of a panic in the model's Init, Update or
// View and panics again, so Bubble Tea still restores the terminal. Bubble
// Tea prints its own report to os.Stderr, which is the null device while
// the TUI runs (see detachTerminal); runGuarded prints the recorded one to
// the real stderr afterwards. Panics in commands' goroutines are not
// recorded: Bubble Tea reports those to os.Stderr only.
type panicGuard struct {
	model tea.Model

	mu    sync.Mutex
	stack []byte
}

func (g *panicGuard) record() {
	if r := recover(); r != nil {
		g.mu.Lock()
		if g.stack == nil {
			g.stack = fmt.Appendf(nil, "panic: %v\n\n%s", r, debug.Stack())
		}
		g.mu.Unlock()
		panic(r)
	}
}

func (g *panicGuard) Init() tea.Cmd {
	defer g.record()
	return g.model.Init()
}

func (g *panicGuard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer g.record()
	next, cmd := g.model.Update(msg)
	g.model = next
	return g, cmd
}

func (g *panicGuard) View() string {
	defer g.record()
	return g.model.View()
}

// runGuarded runs p, whose model is guard, and after a panic writes the
// recorded stack to stderr, once the terminal is restored.
func runGuarded(p *tea.Program, guard *panicGuard, stderr io.Writer) error {
	_, err := p.Run()
	if errors.Is(err, tea.ErrProgramPanic) {
		guard.mu.Lock()
		stack := guard.stack
		guard.mu.Unlock()
		if stack != nil {
			_, _ = fmt.Fprintf(stderr, "s3m crashed. Please report this with the trace below.\n\n%s", stack)
		}
	}
	return err
}
