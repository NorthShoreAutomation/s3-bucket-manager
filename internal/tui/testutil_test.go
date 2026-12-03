package tui

import (
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// namedKeys are the key names key turns into real key types.
var namedKeys = map[string]tea.KeyType{
	"enter": tea.KeyEnter, "esc": tea.KeyEsc, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab,
	"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown, "home": tea.KeyHome, "end": tea.KeyEnd,
	"space": tea.KeySpace, "backspace": tea.KeyBackspace, "delete": tea.KeyDelete,
	"ctrl+c": tea.KeyCtrlC, "ctrl+o": tea.KeyCtrlO,
}

// key is the key press s: a named key ("enter", "tab", "ctrl+c", ...) as its
// real key type, anything else as typed runes. A real type matters where a
// text input has focus: runes "tab" would type the letters.
func key(s string) tea.KeyMsg {
	if t, ok := namedKeys[s]; ok {
		msg := tea.KeyMsg{Type: t}
		if t == tea.KeySpace {
			msg.Runes = []rune{' '}
		}
		return msg
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// step sends msg through Update and returns the command it produced.
func step(a *App, msg tea.Msg) tea.Cmd {
	next, cmd := a.Update(msg)
	*a = next.(App)
	return cmd
}

// typeText types s into a one rune at a time.
func typeText(a *App, s string) {
	for _, r := range s {
		step(a, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// drain runs cmd and every command it batches, and returns the messages.
func drain(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		var out []tea.Msg
		for _, c := range batch {
			out = append(out, drain(c)...)
		}
		return out
	}
	if msg == nil {
		return nil
	}
	return []tea.Msg{msg}
}

// runUntil drains cmd and returns the first message want accepts, or nil.
// The others (ticks and the like) are dropped.
func runUntil(t *testing.T, cmd tea.Cmd, want func(tea.Msg) bool) tea.Msg {
	t.Helper()
	for _, msg := range drain(cmd) {
		if want(msg) {
			return msg
		}
	}
	return nil
}

// withColorProfile renders with profile p for the rest of the test.
func withColorProfile(t *testing.T, p termenv.Profile) {
	t.Helper()
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(p)
	t.Cleanup(func() { lipgloss.SetColorProfile(old) })
}

// hasRow reports whether text holds label, padding, then value on one line.
// It ignores the padding width, so a label column may grow or shrink.
func hasRow(text, label, value string) bool {
	return regexp.MustCompile(regexp.QuoteMeta(label) + ` +` + regexp.QuoteMeta(value)).MatchString(text)
}

// lastLine is the view's last line, the bottom border with the key hints.
func lastLine(view string) string {
	lines := strings.Split(ansi.Strip(view), "\n")
	return lines[len(lines)-1]
}

// awaitN waits for n signals on started, failing the test after a second.
// Concurrency tests use it as a barrier instead of sleeping.
func awaitN(t *testing.T, started <-chan struct{}, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatalf("only %d of %d workers started", i, n)
		}
	}
}

// isTick reports whether msg is a spinner tick or a text-input cursor
// message: they re-arm themselves, so feeding them back never ends. The
// cursor's types are unexported, so they are matched by package.
func isTick(msg tea.Msg) bool {
	if _, ok := msg.(spinner.TickMsg); ok {
		return true
	}
	t := reflect.TypeOf(msg)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t != nil && (t.PkgPath() == "github.com/charmbracelet/bubbles/cursor" || t.PkgPath() == "github.com/charmbracelet/bubbles/textinput")
}

func TestIsTickMatchesOnlySelfRearmingMessages(t *testing.T) {
	for _, msg := range []tea.Msg{spinner.New().Tick(), textinput.Blink()} {
		if !isTick(msg) {
			t.Errorf("%T is not treated as a tick", msg)
		}
	}
	for _, msg := range []tea.Msg{transferTickMsg{}, key("enter"), nil} {
		if isTick(msg) {
			t.Errorf("%T is treated as a tick", msg)
		}
	}
}

// setBuckets makes items the bucket list, filtered and unfiltered alike.
// Tests use it so a change to how the model keeps its lists is one edit.
func setBuckets(m *bucketsModel, items ...bucketItem) {
	m.items = items
	m.fullBuckets = append([]bucketItem(nil), items...)
	// A bucket a test opened before listing it takes its listed row.
	for _, item := range items {
		if m.inBucket() && item.name == m.open.bucket.name {
			m.open.bucket = item
		}
	}
}

// setBrowse makes items the open folder's listing, filtered and
// unfiltered alike.
func setBrowse(m *bucketsModel, items ...awsClient.BrowseItem) {
	m.files.items = items
	m.files.full = append([]awsClient.BrowseItem(nil), items...)
}

// closer returns a func that closes ch once. It also runs at cleanup, so a
// test that fails before releasing its workers does not leave them blocked.
func closer(t *testing.T, ch chan struct{}) func() {
	var once sync.Once
	release := func() { once.Do(func() { close(ch) }) }
	t.Cleanup(release)
	return release
}

// newBucketsModel is the bucket screens for client with their own access
// record and checker.
func newBucketsModel(client *awsClient.Client) bucketsModel {
	return newBuckets(client, newSessionAccess(), newChecker())
}

// newUsersModel is the users screens for client, with no access record.
func newUsersModel(client *awsClient.Client) usersModel { return newUsers(client, nil) }
