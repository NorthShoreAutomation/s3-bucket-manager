package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// wizardStep is a step of the New user wizard, counted from 1 in its top
// border.
type wizardStep int

const (
	stepName       wizardStep = iota + 1 // the username
	stepBucket                           // the bucket to grant
	stepPermission                       // the level to grant
	stepReview                           // the review; Enter creates the user
)

// newUserWizard is the New user popup over the users list: a name, a
// bucket, a permission, then a review that creates the user with one key.
// Esc steps back; on the name it closes, asking first if a name was typed.
type newUserWizard struct {
	step       wizardStep
	name       textinput.Model
	picker     bucketPicker
	bucket     string
	permission model.PermissionLevel
	// partial is set when creation stopped after creating the user, which
	// must not be created again.
	partial bool
	// discard asks before Esc drops a typed name.
	discard discardPrompt
	offset  int
}

func newNewUserWizard() newUserWizard {
	name := textinput.New()
	name.Placeholder = "username"
	name.CharLimit = 64
	name.Focus()
	return newUserWizard{step: stepName, name: name}
}

// goTo moves to step, scrolled to the top.
func (w *newUserWizard) goTo(step wizardStep) {
	w.step = step
	w.offset = 0
	w.discard = discardPrompt{}
}

// username is the typed name, trimmed.
func (w newUserWizard) username() string { return strings.TrimSpace(w.name.Value()) }

// who is whom the bucket step picks for.
func (w newUserWizard) who() string { return "Choose a bucket for " + clean(w.username()) }

func (w newUserWizard) update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd) {
	if w.step != stepBucket && m.pageKey(&w.offset, msg) {
		return w, nil
	}
	switch w.step {
	case stepName:
		if handled, discard := w.discard.key(msg.String(), w.name.Value() != ""); handled {
			if discard {
				m.setMessage("")
				return nil, nil
			}
			return w, nil
		}
		if msg.String() != "enter" {
			var cmd tea.Cmd
			w.name, cmd = w.name.Update(msg)
			return w, cmd
		}
		if w.username() == "" {
			m.setMessageError("", plainError("Enter a username."))
			return w, nil
		}
		w.goTo(stepBucket)
		m.errs.clear(errUserPicker) // an earlier picker's failure
		return w, w.picker.start(*m, "")
	case stepBucket:
		if w.picker.key(msg, m.pickerRows(w.picker, w.who(), m.listErr())) {
			return w, nil
		}
		switch msg.String() {
		case "enter":
			if b, ok := w.picker.selected(); ok && !w.picker.loading {
				w.bucket = b.name
				w.goTo(stepPermission)
			}
		case "esc":
			w.goTo(stepName)
			w.name.Focus()
			return w, textinput.Blink
		case "r":
			return w, w.picker.start(*m, "")
		}
	case stepPermission:
		if msg.String() == "esc" {
			w.goTo(stepBucket)
		} else if p, ok := permissionKey(msg.String()); ok {
			w.permission = p
			w.goTo(stepReview)
		}
	case stepReview:
		switch msg.String() {
		case "esc":
			w.goTo(stepPermission)
		case "enter":
			if w.partial {
				return w, nil
			}
			ctx, id := m.mutation.start()
			client, username, bucket, permission := m.client, w.username(), w.bucket, w.permission
			return w, func() tea.Msg {
				key, written, err := client.CreateManagedUserReport(ctx, username, []model.BucketAccess{{Bucket: bucket, Permission: permission}})
				note := ""
				if written.SelfReadOmitted {
					note = awsClient.SelfReadOmittedNote
				}
				return usersResultMsg{id: id, kind: resultCreate, username: username, key: key, note: note, err: err}
			}
		}
	}
	return w, nil
}

// applyBuckets shows the bucket step's list; the bucket chosen before
// stays chosen.
func (w newUserWizard) applyBuckets(m *usersModel, r usersResultMsg) usersPopup {
	if w.step == stepBucket && w.picker.accepts(r) {
		m.errs.set(errUserPicker, r.err)
		w.picker.apply(r, nil, w.bucket)
	}
	return w
}

// view draws the wizard over the users list, whose status line it shows
// itself.
func (w newUserWizard) view(m usersModel) string {
	width, height := m.size()
	base := m
	base.popup = nil
	base.setMessage("")
	return w.frame(m).render(base.view(), width, height)
}

func (w newUserWizard) frame(m usersModel) popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	f := popupFrame{title: "New user", step: int(w.step), steps: 4, size: popupMedium, keepLast: true, cursor: -1, offset: w.offset}
	notice := func() []string {
		if lines := m.dialogStatus(m.listErr(), m.message, inner); lines != nil {
			return append([]string{""}, lines...)
		}
		return nil
	}
	switch w.step {
	case stepName:
		w.name.Width = max(8, inner-4)
		f.lines = append([]string{"New username:", w.name.View()}, notice()...)
		f.hints = []keyHint{{"Enter", "next"}, {"Esc", "cancel"}}
		if w.discard.asking {
			f.status = w.discard.status()
			f.hints = discardHints
		}
	case stepBucket:
		f.offset = 0
		f.lines = m.pickerLines(w.picker, w.who(), m.listErr(), false)
		f.hints = m.pickerHints(w.picker, false)
	case stepPermission:
		f.lines = permissionPicker(w.username(), w.bucket, "", w.permission, inner)
		f.hints = permissionHints
	case stepReview:
		f.lines = append(f.lines, "Review the new user:", "")
		f.lines = append(f.lines, kvBlock([]kv{{"Username", clean(w.name.Value())}, {"Bucket", clean(w.bucket)}, {"Access", permissionLabel(w.permission)}}, inner)...)
		f.lines = append(f.lines, "", dimStyle.Render("Creates the IAM user, its s3m policy and one access key."))
		f.hints = []keyHint{{"Enter", "create user"}, {"Esc", "back"}}
		if w.partial {
			f.lines = append(f.lines, "", "Creation stopped after creating the user.", "Review the existing user in IAM.", "Do not repeat Create.")
			f.hints = []keyHint{{"Esc", "back"}}
		}
		if m.mutation.running {
			f.hints = cancelWaitHints
		}
		f.lines = append(f.lines, notice()...)
	}
	return f
}

func (w newUserWizard) visibleError(m usersModel) error {
	if w.step == stepBucket {
		if err := m.errs.get(errUserPicker); err != nil {
			return err
		}
	}
	return detailsOf(m.messageErr())
}

func (w newUserWizard) typing(usersModel) bool { return w.step == stepName || w.picker.filter.active }
