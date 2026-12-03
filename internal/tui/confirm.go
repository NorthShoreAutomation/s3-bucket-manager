package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/confirm"
)

// confirmSpec is the one confirmation every destructive or access-changing
// action uses. Its tier says what Enter needs (see internal/confirm): a
// review, "yes" in any case, or the exact name. Enter's hint names the
// action ("Enter delete"), and Esc cancels.
type confirmSpec struct {
	tier   confirm.Tier
	title  string   // the dialog title, e.g. "Delete file"
	action string   // the button label, e.g. "Delete"
	want   string   // the name to type, raw (TypeName only)
	lines  []string // what will happen, already cleaned
}

// confirmField is the typed text of the confirmation that is open.
type confirmField struct {
	input    textinput.Model
	mismatch bool // Enter was pressed with the wrong text
}

func newConfirmField() confirmField {
	in := textinput.New()
	in.CharLimit = 1024
	in.Prompt = "> "
	return confirmField{input: in}
}

// start clears the field for a new confirmation.
func (f *confirmField) start() tea.Cmd {
	f.input.SetValue("")
	f.mismatch = false
	f.input.Focus()
	return textinput.Blink
}

// confirmResult is what a key did to a confirmation.
type confirmResult int

const (
	confirmOpen confirmResult = iota
	confirmAccepted
	confirmCancelled
)

// handle applies a key. Enter accepts only when the typed text matches;
// otherwise the dialog stays open and says what to type.
func (c confirmSpec) handle(f *confirmField, msg tea.KeyMsg) (confirmResult, tea.Cmd) {
	switch msg.String() {
	case "esc":
		f.mismatch = false
		return confirmCancelled, nil
	case "enter":
		if confirm.Matches(c.tier, c.want, f.input.Value()) {
			f.mismatch = false
			f.input.Blur()
			return confirmAccepted, nil
		}
		f.mismatch = true
		return confirmOpen, nil
	}
	if c.tier == confirm.Review {
		return confirmOpen, nil
	}
	f.mismatch = false
	var cmd tea.Cmd
	f.input, cmd = f.input.Update(msg)
	return confirmOpen, cmd
}

// word is what to type, as shown.
func (c confirmSpec) word() string { return confirm.Word(c.tier, c.want) }

// body is the dialog text: what will happen, then what to type.
func (c confirmSpec) body(f confirmField) string {
	lines := append([]string{}, c.lines...)
	if c.tier != confirm.Review {
		lines = append(lines, "", "Type "+strongStyle.Render(c.word())+" to confirm:", f.input.View())
		if f.mismatch {
			lines = append(lines, warningStyle.Render("Type "+c.word()+" exactly to continue."))
		}
	}
	return strings.Join(lines, "\n")
}

// hints name the action on Enter; Esc cancels.
func (c confirmSpec) hints() []keyHint {
	return []keyHint{{"Enter", strings.ToLower(c.action)}, {"Esc", "cancel"}}
}

// frame is the confirmation popup, with extra (status and notices) under
// the body.
func (c confirmSpec) frame(f confirmField, width, preferred, offset int, extra string) popupFrame {
	// Wrap at word boundaries so names and paths break cleanly.
	body := wrapWords(c.body(f)+extra, innerWidth(dialogWidth(width, preferred)))
	return popupFrame{title: c.title, size: dialogSize(preferred), body: body, hints: c.hints(), offset: offset, cursor: -1, fit: true}
}

// render draws the confirmation over base.
func (c confirmSpec) render(f confirmField, base string, width, height, preferred, offset int, extra string) string {
	return c.frame(f, width, preferred, offset, extra).render(base, width, height)
}

// lastFour is the end of an access key ID that deleting it asks for.
func lastFour(id string) string {
	if len(id) <= 4 {
		return id
	}
	return id[len(id)-4:]
}
