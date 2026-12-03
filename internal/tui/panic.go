package tui

import (
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"sync"
	"sync/atomic"

	tea "github.com/charmbracelet/bubbletea"
)

// panicGuard records the first panic in the model's Init, Update or View,
// or in a command s3m wraps (see guardCmd), and panics again, so Bubble
// Tea still shuts down and restores the terminal. Bubble Tea prints the
// panic value to stdout, but the stack to os.Stderr, which is the null
// device while credential_process helpers are detached (see
// detachTerminal); runGuarded prints the recorded stack to the real stderr
// afterwards.
type panicGuard struct {
	model tea.Model

	mu    sync.Mutex
	stack []byte
}

// activeGuard is the guard of the running program, for commands to record
// their panics in; nil when no program runs.
var activeGuard atomic.Pointer[panicGuard]

// recordPanic records r with the current stack in g, keeping the first.
func (g *panicGuard) recordPanic(r any) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stack == nil {
		g.stack = fmt.Appendf(nil, "panic: %v\n\n%s", r, debug.Stack())
	}
}

func (g *panicGuard) record() {
	if r := recover(); r != nil {
		g.recordPanic(r)
		panic(r)
	}
}

// recordCommandPanic is deferred by commands: it records a panic in the
// running program's guard and panics again.
func recordCommandPanic() {
	if r := recover(); r != nil {
		activeGuard.Load().recordPanic(r)
		panic(r)
	}
}

// guardCmd wraps cmd so a panic in it is recorded. The commands of a
// tea.Batch it returns are wrapped too; a tea.Sequence's are not, but
// withTask and checker.run guard themselves.
func guardCmd(cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		defer recordCommandPanic()
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			wrapped := make(tea.BatchMsg, len(batch))
			for i, c := range batch {
				wrapped[i] = guardCmd(c)
			}
			return wrapped
		}
		return msg
	}
}

func (g *panicGuard) Init() tea.Cmd {
	defer g.record()
	return guardCmd(g.model.Init())
}

func (g *panicGuard) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	defer g.record()
	next, cmd := g.model.Update(msg)
	g.model = next
	return g, guardCmd(cmd)
}

func (g *panicGuard) View() string {
	defer g.record()
	return g.model.View()
}

// runGuarded runs p, whose model is guard. After a panic, once the
// terminal is restored, it writes the recorded stack to stderr, or a line
// saying a background task crashed when nothing was recorded. A nil
// stderr writes nothing: Bubble Tea's own report then reaches the user.
func runGuarded(p *tea.Program, guard *panicGuard, stderr io.Writer) error {
	activeGuard.Store(guard)
	defer activeGuard.CompareAndSwap(guard, nil)
	_, err := p.Run()
	if !errors.Is(err, tea.ErrProgramPanic) || stderr == nil {
		return err
	}
	guard.mu.Lock()
	stack := guard.stack
	guard.mu.Unlock()
	if stack == nil {
		_, _ = fmt.Fprintln(stderr, "s3m crashed in a background task; its stack trace was not recorded.")
		return err
	}
	_, _ = fmt.Fprintf(stderr, "s3m crashed. Please report this with the trace below.\n\n%s", stack)
	return err
}
