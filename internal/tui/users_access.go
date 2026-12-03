package tui

import (
	"context"
	"errors"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

// userAccess is the open user and their bucket access: the grants s3m
// wrote, filtered, with the cursor, loading flag and latest guard. The
// access keys screen is for the same user.
type userAccess struct {
	listState
	user    string
	items   []model.BucketAccess
	filter  userFilter
	loading bool
	known   bool // items is the user's full access
	load    latest
	// assignAfterLoad opens Add bucket access once the access loads.
	assignAfterLoad bool
}

// indices are the grants the filter shows, as indexes into items.
func (a userAccess) indices() []int {
	var out []int
	for i, g := range a.items {
		if a.filter.matches(g.Bucket) {
			out = append(out, i)
		}
	}
	return out
}

// clamp keeps the cursor on a shown grant.
func (a *userAccess) clamp() {
	a.cursor = max(0, min(a.cursor, len(a.indices())-1))
}

// openUser shows username's bucket access, loading it.
func (m usersModel) openUser(username string) (usersModel, tea.Cmd) {
	m.detail.user = username
	m.detail.listState = listState{}
	m.detail.filter = userFilter{}
	m.mode = usersDetail
	m.detail.items = nil
	m.detail.known = false
	return m.loadAccess()
}

// closeUser forgets the open user and their access. The latest guard and
// assignAfterLoad stay as they were.
func (m *usersModel) closeUser() {
	m.detail = userAccess{load: m.detail.load, assignAfterLoad: m.detail.assignAfterLoad}
	m.setDetailMessage("")
}

// loadAccess reads the open user's bucket access.
func (m usersModel) loadAccess() (usersModel, tea.Cmd) {
	m.detail.loading = true
	id, username, client := m.detail.load.next(), m.detail.user, m.client
	return m, func() tea.Msg {
		access, err := client.GetUserBucketAccess(context.Background(), username)
		return usersResultMsg{id: id, kind: resultAccess, username: username, access: access, err: err}
	}
}

// applyAccess shows an access result for the open user.
func (m usersModel) applyAccess(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.detail.load.current(r.id) || r.username != m.detail.user {
		return m, nil
	}
	m.detail.loading = false
	assign := m.detail.assignAfterLoad && m.popup == nil && m.mode == usersDetail
	m.detail.assignAfterLoad = false
	if errors.Is(r.err, awsClient.ErrCustomisedPolicy) {
		// Read-only: the s3m grants plus the "edit in IAM" note. The
		// client refuses any change to a customised policy.
		m.detail.items = append([]model.BucketAccess(nil), r.access...)
		m.detail.known = false
		m.setDetailError(r.err)
	} else if r.err != nil {
		m.setDetailError(r.err)
	} else {
		m.detail.items = append([]model.BucketAccess(nil), r.access...)
		m.detail.known = true
		m.setDetailMessage("")
		m.detail.clamp()
		if assign {
			return m, m.addAccess()
		}
	}
	return m, nil
}

// applyPermission shows a changed grant: the access applied, then reads
// it back.
func (m usersModel) applyPermission(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.mutation.current(r.id) || r.username != m.detail.user {
		return m, nil
	}
	m.mutation.finish()
	m.detail.loading = false
	if r.err != nil {
		m.setDetailError(r.err)
		return m, nil
	}
	m.detail.items = append([]model.BucketAccess(nil), r.access...)
	m.detail.known = true
	m.setDetailMessage(r.message)
	m.detailNote = r.note
	m.popup = nil
	m.mode = usersDetail
	m.detail.clamp()
	return m.loadAccess()
}

// updateDetail handles a key on a user's bucket access.
func (m usersModel) updateDetail(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.detail.filter.key(msg) {
		m.detail.listState = listState{}
		return m, nil
	}
	indices := m.detail.indices()
	m.detail.move(msg.String(), len(indices), m.accessRows())
	if m.customisedPolicy() {
		switch msg.String() {
		case "enter", "e", "a", "x":
			return m, nil // the notice says why; s3m never rewrites this policy
		}
	}
	switch msg.String() {
	case "enter", "e":
		if !m.detail.loading && len(indices) > 0 {
			a := m.detail.items[indices[m.detail.cursor]]
			m.popup = accessEdit{action: editChange, step: editPickPermission, bucket: a.Bucket, old: a.Permission, permission: a.Permission}
		}
	case "a":
		if !m.detail.loading && (m.detail.known || m.detail.items != nil) {
			return m, m.addAccess()
		}
	case "x":
		if !m.detail.loading && len(indices) > 0 {
			a := m.detail.items[indices[m.detail.cursor]]
			m.popup = accessEdit{action: editRemove, step: editReview, bucket: a.Bucket, old: a.Permission, access: copyAccessWithout(m.detail.items, a.Bucket)}
			return m, m.confirmField.start()
		}
	case "r":
		return m.loadAccess()
	case "K":
		m.mode = usersKeys
		return m.loadKeys()
	case "esc", "left", "h":
		m.mode = usersList
		m.closeUser()
	}
	return m, nil
}

// customisedPolicy reports whether the user's s3m policy holds statements s3m
// did not write. s3m shows its own grants read-only and never rewrites it.
func (m usersModel) customisedPolicy() bool {
	return errors.Is(m.detailErr(), awsClient.ErrCustomisedPolicy)
}

// accessRows is how many grants show on a user's bucket access: the
// panel's body less the lines above the table, the header and its rule.
func (m usersModel) accessRows() int {
	width, height := m.size()
	return max(1, m.detailChrome("Bucket access", width).bodyRows(height)-len(m.accessHead(innerWidth(width)))-2)
}

// accessHead is the lines above a user's bucket access table: the
// customised-policy notice and the filter, when they show.
func (m usersModel) accessHead(inner int) []string {
	var head []string
	if m.customisedPolicy() {
		head = append(head, noticeLines("Customised policy", []string{
			"This user's s3m policy was changed outside s3m, so s3m won't edit it.",
			"Edit it in IAM. The grants s3m wrote are listed below.",
		}, inner-2, "")...)
		head = append(head, "")
	}
	if line := filterLine(m.detail.filter, len(m.detail.indices()), len(m.detail.items)); line != "" {
		head = append(head, line)
	}
	return head
}

func (m usersModel) viewDetail() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := m.detailChrome("Bucket access", width)
	p.hints = filterHints(m.detail.filter.active)
	if p.hints == nil {
		p.hints = screenHints(screenIDUserAccess, m.record, "", "", "e", "a", "x", "K", "/", "esc")
	}
	if m.detail.loading {
		p.lines = []string{"Loading access..."}
		return p.render(width, height)
	}
	if !m.detail.known && m.detail.items == nil {
		p.lines = []string{"", "  Current bucket access is unavailable. Press r to retry."}
		p.hints = permitted([]gatedHint{{keyHint{"r", "retry"}, capNone}, hintFor(screenIDUserAccess, "K"), hintFor(screenIDUserAccess, "esc"), commandsHint}, m.record, "", "")
		return p.render(width, height)
	}
	if m.customisedPolicy() {
		p.hints = screenHints(screenIDUserAccess, m.record, "", "", "K", "/", "esc")
	}
	indices := m.detail.indices()
	p.right = plural(len(m.detail.items), "bucket")
	p.lines = m.accessHead(inner)
	if len(indices) == 0 {
		p.lines = append(p.lines, "", "  No matching bucket access. Press a to add access.")
		return p.render(width, height)
	}
	nameWidth := 24
	for _, i := range indices {
		nameWidth = max(nameWidth, ansi.StringWidth(clean(m.detail.items[i].Bucket))+2)
	}
	nameWidth = max(10, min(nameWidth, inner-2-2-26))
	p.lines = append(p.lines, tableHeader("  "+pad("BUCKET", nameWidth)+"  PERMISSION", inner)...)
	start, end := m.detail.window(len(indices), m.accessRows())
	for row := start; row < end; row++ {
		a := m.detail.items[indices[row]]
		cells := pad(middleTruncate(clean(a.Bucket), nameWidth), nameWidth) + "  " + permissionLabel(a.Permission)
		if row == m.detail.cursor {
			p.lines = append(p.lines, cursorRow(cells, inner))
			continue
		}
		p.lines = append(p.lines, "  "+cells)
	}
	return p.render(width, height)
}
