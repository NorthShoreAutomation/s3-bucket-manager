package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
)

// keyAction is the change the access-key dialogs make. Its text is shown
// in the review.
type keyAction string

const (
	keyCreate     keyAction = "create"
	keyActivate   keyAction = "activate"
	keyDeactivate keyAction = "deactivate"
	keyDelete     keyAction = "delete"
)

// keyManager is a user's access keys.
type keyManager struct {
	listState
	items   []model.AccessKey
	loading bool
	known   bool // items is the user's full key list
	load    latest
	// sessionKeyID is the key this session signs with.
	sessionKeyID string
}

// start loads username's keys.
func (k *keyManager) start(m usersModel, username string) tea.Cmd {
	k.loading = true
	id, client := k.load.next(), m.client
	return func() tea.Msg {
		keys, err := client.ListAccessKeys(context.Background(), username)
		return usersResultMsg{id: id, kind: resultKeys, username: username, keys: keys, err: err}
	}
}

// apply shows a key list result: the keys, or none when err is set.
func (k *keyManager) apply(keys []model.AccessKey, err error) {
	k.loading = false
	if err != nil {
		k.items = nil
		k.known = false
		return
	}
	k.items = append([]model.AccessKey(nil), keys...)
	k.known = true
	k.cursor = max(0, min(k.cursor, len(k.items)-1))
}

// confirmSpec is the confirmation the key change asks for. sessionKeyID is
// the key this session signs with.
func (c keyChange) confirmSpec(sessionKeyID string) confirmSpec {
	lines := strings.Split(c.dialogBody(sessionKeyID), "\n")
	switch c.action {
	case keyCreate:
		return confirmSpec{tier: confirm.Review, title: "Create access key", action: "Create key", lines: lines}
	case keyActivate:
		return confirmSpec{tier: confirm.Review, title: "Activate access key", action: "Activate key", lines: lines}
	case keyDeactivate:
		return confirmSpec{tier: confirm.TypeYes, title: "Deactivate access key", action: "Deactivate key", lines: lines}
	case keyDelete:
		return confirmSpec{tier: confirm.TypeName, title: "Delete access key", action: "Delete key", want: lastFour(c.target.AccessKeyID), lines: lines}
	}
	return confirmSpec{tier: confirm.TypeYes, title: "Confirm", action: "Apply"}
}

func (c keyChange) dialogBody(sessionKeyID string) string {
	if c.action == keyCreate {
		return "Create new key. Existing keys remain active.\n\n1. Save or copy the new secret.\n2. Update dependent applications.\n3. Select the old key and explicitly deactivate it.\n4. Verify applications before deleting the old key."
	}
	s := fmt.Sprintf("Selected key: %s\nCurrent status: %s\nAction: %s", clean(c.target.AccessKeyID), clean(c.target.Status), c.action)
	if sessionKeyID != "" && c.target.AccessKeyID == sessionKeyID {
		s += "\n" + warningStyle.Render("This key is used by the current session. Access may stop.")
	}
	if c.action == keyDeactivate {
		s += "\nConfirm dependent applications use a replacement.\nYou can reactivate this key if needed."
	}
	if c.action == keyDelete {
		s += "\nVerify the replacement works before deleting this key.\nDeletion cannot be reversed. To confirm, type the key ID's last 4 characters."
	}
	return s
}

func (m usersModel) loadKeys() (usersModel, tea.Cmd) {
	cmd := m.keys.start(m, m.detail.user)
	return m, cmd
}

// applyKeys shows a key list result for the open user.
func (m usersModel) applyKeys(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.keys.load.current(r.id) || r.username != m.detail.user {
		return m, nil
	}
	m.keys.apply(r.keys, r.err)
	if r.err != nil {
		m.setDetailError(r.err)
	} else {
		m.setDetailMessage("")
	}
	return m, nil
}

// applyKeyChange shows an activated, deactivated or deleted key, closing
// the review and reading the keys again.
func (m usersModel) applyKeyChange(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.mutation.current(r.id) || r.username != m.detail.user {
		return m, nil
	}
	m.mutation.finish()
	if r.err != nil {
		m.setDetailError(r.err)
		return m, nil
	}
	m.popup = nil
	m.mode = usersKeys
	m.setDetailMessage(r.message)
	return m.loadKeys()
}

// updateKeys handles a key on the access keys screen.
func (m usersModel) updateKeys(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	k := &m.keys
	k.move(msg.String(), len(k.items), m.keyRows())
	switch msg.String() {
	case "esc", "left", "h":
		m.mode = usersDetail
		return m, nil
	case "r":
		return m.loadKeys()
	case "c":
		if k.loading {
			return m, nil
		}
		if !k.known {
			m.setDetailError(plainError("Key count is unknown. Refresh the key list before creating a key."))
			return m, nil
		}
		if len(k.items) >= 2 {
			m.setDetailError(plainError("Two keys already exist. Deactivate and delete an unused key before creating another."))
			return m, nil
		}
		return m, m.openKeyChange(keyCreate, model.AccessKey{})
	case "x", "t":
		if k.loading || len(k.items) == 0 {
			return m, nil
		}
		target := k.items[k.cursor]
		if msg.String() == "x" {
			if target.Status != "Inactive" {
				m.setDetailError(plainError("Deactivate this key and verify its replacement before deleting it."))
				return m, nil
			}
			return m, m.openKeyChange(keyDelete, target)
		}
		// t toggles: an active key is deactivated, an inactive one activated.
		switch target.Status {
		case "Active":
			return m, m.openKeyChange(keyDeactivate, target)
		case "Inactive":
			return m, m.openKeyChange(keyActivate, target)
		}
	}
	return m, nil
}

// openKeyChange opens the review of action on target, the selected key.
// Creating a key has no target.
func (m *usersModel) openKeyChange(action keyAction, target model.AccessKey) tea.Cmd {
	m.popup = keyChange{action: action, target: target}
	return m.confirmField.start()
}

// keyChange reviews creating, activating, deactivating or deleting an
// access key, over the keys.
type keyChange struct {
	action keyAction
	target model.AccessKey
	offset int
}

func (c keyChange) update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd) {
	if m.pageKey(&c.offset, msg) {
		return c, nil
	}
	result, typed := c.confirmSpec(m.keys.sessionKeyID).handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		return nil, nil
	case confirmOpen:
		return c, typed
	}
	ctx, id := m.mutation.start()
	client, username, action, keyID := m.client, m.detail.user, c.action, c.target.AccessKeyID
	return c, func() tea.Msg {
		if action == keyCreate {
			key, err := client.RotateAccessKey(ctx, username)
			return usersResultMsg{id: id, kind: resultNewKey, username: username, key: key, err: err}
		}
		var err error
		if action == keyDelete {
			keys, listErr := client.ListAccessKeys(ctx, username)
			if listErr != nil {
				err = listErr
			} else {
				inactive := false
				for _, key := range keys {
					if key.AccessKeyID == keyID && key.Status == "Inactive" {
						inactive = true
					}
				}
				if !inactive {
					err = errors.New("This key is no longer inactive. Refresh and review before deleting.")
				} else {
					err = client.DeleteAccessKey(ctx, username, keyID)
				}
			}
		} else {
			err = client.SetAccessKeyActive(ctx, username, keyID, action == keyActivate)
		}
		return usersResultMsg{id: id, kind: resultKeyChange, username: username, message: fmt.Sprintf("Key %s: %s complete.", keyID, action), err: err}
	}
}

func (c keyChange) view(m usersModel) string {
	width, height := m.size()
	base := m
	base.popup = nil
	return c.confirmSpec(m.keys.sessionKeyID).render(m.confirmField, base.view(), width, height, popupMedium, c.offset, m.detailExtra())
}

func (keyChange) visibleError(m usersModel) error { return detailsOf(m.detailErr()) }

func (c keyChange) typing(m usersModel) bool {
	return c.confirmSpec(m.keys.sessionKeyID).tier != confirm.Review
}

// keyRows is how many keys show: the panel's body less the column header
// and its rule.
func (m usersModel) keyRows() int {
	width, height := m.size()
	return max(1, m.detailChrome("Access keys", width).bodyRows(height)-2)
}

func (m usersModel) viewKeys() string {
	width, height := m.size()
	inner := innerWidth(width)
	k := m.keys
	p := m.detailChrome("Access keys", width)
	p.hints = screenHints(screenIDUserKeys, m.record, "", "", "c", "t", "x", "r", "esc")
	if k.loading {
		p.lines = []string{"Loading keys..."}
		return p.render(width, height)
	}
	if len(k.items) == 0 {
		p.lines = []string{"", "  No keys found. Press c to create one."}
		return p.render(width, height)
	}
	p.right = plural(len(k.items), "key")
	idWidth := max(12, min(24, inner-2-2-10-2-10))
	p.lines = tableHeader("  "+pad("KEY ID", idWidth)+"  "+pad("STATUS", 10)+"  CREATED", inner)
	start, end := k.window(len(k.items), m.keyRows())
	for row := start; row < end; row++ {
		key := k.items[row]
		id, status := clean(key.AccessKeyID), clean(key.Status)
		if status == "" {
			status = "Unknown"
		}
		state := dotUnknown
		switch status {
		case "Active":
			state = dotGood
		case "Inactive":
			state = dotInactive
		}
		created := key.CreateDate.Format("2006-01-02")
		if row == k.cursor {
			p.lines = append(p.lines, cursorRow(pad(id, idWidth)+"  "+pad(ansi.Strip(stateDot(state))+" "+status, 10)+"  "+created, inner))
			continue
		}
		p.lines = append(p.lines, "  "+pad(id, idWidth)+"  "+stateDot(state)+" "+pad(status, 8)+"  "+dimStyle.Render(created))
	}
	return p.render(width, height)
}
