package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
)

// userList is the managed users: the list, filtered, with the cursor,
// loading flag and latest guard.
type userList struct {
	listState
	items   []userItem
	filter  userFilter
	loading bool
	load    latest
}

// indices are the users the filter shows, as indexes into items.
func (l userList) indices() []int {
	var out []int
	for i, u := range l.items {
		if l.filter.matches(u.name) {
			out = append(out, i)
		}
	}
	return out
}

// replace shows items, keeping the cursor on the same user when it is
// still listed.
func (l *userList) replace(items []userItem) {
	focused := ""
	indices := l.indices()
	if l.cursor >= 0 && l.cursor < len(indices) {
		focused = l.items[indices[l.cursor]].name
	}
	l.items = append([]userItem(nil), items...)
	indices = l.indices()
	l.cursor = max(0, min(l.cursor, len(indices)-1))
	for i, index := range indices {
		if l.items[index].name == focused {
			l.cursor = i
			break
		}
	}
}

// init loads the users.
func (m *usersModel) init() tea.Cmd {
	m.list.loading = true
	id, client := m.list.load.next(), m.client
	return func() tea.Msg {
		users, err := client.ListManagedUsers(context.Background())
		items := make([]userItem, len(users))
		for i, u := range users {
			items[i] = userItem{name: u.Name, keyCount: u.KeyCount, keyCountKnown: u.KeyCountKnown, created: u.CreateDate.Format("2006-01-02")}
		}
		return usersResultMsg{id: id, kind: resultList, items: items, err: err}
	}
}

func (m usersModel) loadUsers() (usersModel, tea.Cmd) { cmd := m.init(); return m, cmd }

// applyList shows a users list result. A failed action's error stays.
func (m usersModel) applyList(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.list.load.current(r.id) {
		return m, nil
	}
	m.list.loading = false
	m.list.replace(r.items)
	switch {
	case r.err != nil && len(r.items) == 0:
		m.setListLineError(errUserList, "Could not load users: ", r.err)
	case r.err != nil:
		m.setListLineError(errUserList, "Partial user list: ", r.err)
	case m.errs.get(errUserList) != nil:
		m.setMessage("")
	}
	return m, nil
}

// applyListChange shows the result of refreshing the policies or deleting
// a user.
func (m usersModel) applyListChange(r usersResultMsg) (usersModel, tea.Cmd) {
	if !m.mutation.current(r.id) {
		return m, nil
	}
	m.mutation.finish()
	if r.kind == resultRefresh {
		m.popup = nil
		m.mode = usersList
		switch {
		case r.err != nil && errors.Is(r.err, context.Canceled):
			// The policies written before the cancel stay written.
			line := "Refresh cancelled after updating " + plural(r.count, "user")
			if len(r.skipped) > 0 {
				line += fmt.Sprintf(", with %d skipped (%s)", len(r.skipped), quoteNames(r.skipped))
			}
			m.setMessageError("", reword(line+"."+r.notes, r.err))
		case r.err != nil:
			// The error already says how many were updated and skipped.
			m.setMessageError("", reword(shownLine(r.err)+r.notes, r.err))
			if isDenial(r.err) {
				// A denial shows as a notice of its own, without the
				// rewording; the notes go in it as its last sentences.
				r.note = strings.TrimSpace(r.notes + " " + r.note)
			}
		default:
			m.setMessage(r.message + r.notes)
		}
		m.note = r.note
		return m, nil
	}
	if r.err != nil {
		m.setMessageError("", r.err)
		return m, nil
	}
	m.setMessage(r.message)
	m.popup = nil
	m.mode = usersList
	return m.loadUsers()
}

// updateList handles a key on the users list.
func (m usersModel) updateList(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.list.filter.key(msg) {
		m.list.listState = listState{}
		return m, nil
	}
	indices := m.list.indices()
	m.list.move(msg.String(), len(indices), m.listRows())
	switch msg.String() {
	case "esc":
		if m.list.filter.query != "" {
			m.list.filter.query = ""
			m.list.listState = listState{}
		}
	case "c":
		m.closeUser()
		m.popup = newNewUserWizard()
		m.setMessage("")
		return m, textinput.Blink
	case "r":
		return m.loadUsers()
	case "x":
		if len(indices) > 0 {
			m.popup = deleteUser{user: m.list.items[indices[m.list.cursor]].name}
			return m, m.confirmField.start()
		}
	case "R":
		if !m.list.loading {
			m.popup = refreshPolicies{}
			m.setMessage("")
			return m, m.confirmField.start()
		}
	case "enter", "right", "l", "e", "a":
		if len(indices) > 0 {
			// a opens the add-bucket picker once the user's current access
			// has loaded, so the new grant never replaces unread access.
			m.detail.assignAfterLoad = msg.String() == "a"
			return m.openUser(m.list.items[indices[m.list.cursor]].name)
		}
	case "K":
		if len(indices) > 0 {
			m.detail.user = m.list.items[indices[m.list.cursor]].name
			m.mode = usersKeys
			return m.loadKeys()
		}
	}
	return m, nil
}

// deleteUser deletes a user once their name is typed.
type deleteUser struct {
	user   string
	offset int
}

func (d deleteUser) spec(usersModel) confirmSpec {
	return confirmSpec{tier: confirm.TypeName, title: "Delete user", action: "Delete user", want: d.user, lines: []string{
		warningStyle.Render("Delete user " + clean(d.user) + " and all their access keys?"),
		"Their policies are removed too. This cannot be undone."}}
}

func (d deleteUser) update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd) {
	if m.pageKey(&d.offset, msg) {
		return d, nil
	}
	result, typed := d.spec(*m).handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		return nil, nil
	case confirmOpen:
		return d, typed
	}
	ctx, id := m.mutation.start()
	client, username := m.client, d.user
	return d, func() tea.Msg {
		err := client.DeleteManagedUser(ctx, username)
		return usersResultMsg{id: id, kind: resultDelete, username: username, message: fmt.Sprintf("Deleted user %q", username), err: err}
	}
}

func (d deleteUser) view(m usersModel) string { return m.listConfirm(d.spec(m), d.offset) }

func (deleteUser) visibleError(m usersModel) error { return detailsOf(m.messageErr()) }

func (d deleteUser) typing(m usersModel) bool { return d.spec(m).tier != confirm.Review }

// refreshPolicies is the R review: typing REFRESH and Enter re-applies
// every managed user's current access, which adds self-read.
type refreshPolicies struct{ offset int }

func (refreshPolicies) spec(m usersModel) confirmSpec {
	return confirmSpec{tier: confirm.TypeName, title: "Refresh s3m policies", action: "Refresh", want: "REFRESH", lines: []string{
		fmt.Sprintf("Re-apply current access for %s", plural(len(m.list.items), "managed user")),
		"(adds self-read). Each user's access stays the same."}}
}

func (r refreshPolicies) update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd) {
	if m.pageKey(&r.offset, msg) {
		return r, nil
	}
	result, typed := r.spec(*m).handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		return nil, nil
	case confirmOpen:
		return r, typed
	}
	ctx, id := m.mutation.start()
	client := m.client
	return r, func() tea.Msg {
		res, err := client.RefreshManagedPolicies(ctx)
		msg := fmt.Sprintf("Refreshed s3m policies for %s.", plural(res.Updated, "managed user"))
		return usersResultMsg{id: id, kind: resultRefresh, count: res.Updated, skipped: res.Skipped, message: msg, notes: refreshNotes(res), note: selfReadNote(res.SelfReadOmitted...), err: err}
	}
}

// refreshNotes are the sentences a refresh adds to its result line: the
// users left alone for their customised policies, named, or "". Users whose policy left
// out self-read are named in the note box (selfReadNote).
func refreshNotes(res awsClient.RefreshResult) string {
	var notes string
	if n := len(res.Customised); n > 0 {
		notes += fmt.Sprintf(" Skipped %s with customised policies (%s); edit in IAM.", plural(n, "user"), quoteNames(res.Customised))
	}
	return notes
}

// quoteNames lists up to five names, quoted, and counts the rest.
func quoteNames(names []string) string {
	shown := names[:min(5, len(names))]
	quoted := make([]string, len(shown))
	for i, n := range shown {
		quoted[i] = fmt.Sprintf("%q", clean(n))
	}
	out := strings.Join(quoted, ", ")
	if rest := len(names) - len(shown); rest > 0 {
		out += fmt.Sprintf(" and %d more", rest)
	}
	return out
}

func (r refreshPolicies) view(m usersModel) string { return m.listConfirm(r.spec(m), r.offset) }

func (refreshPolicies) visibleError(m usersModel) error { return detailsOf(m.messageErr()) }

func (r refreshPolicies) typing(m usersModel) bool { return r.spec(m).tier != confirm.Review }

// listConfirm draws a confirmation over the users list, with the list's
// status under its body.
func (m usersModel) listConfirm(spec confirmSpec, offset int) string {
	width, height := m.size()
	base := m
	base.popup = nil
	extra := ""
	if lines := m.dialogStatus(m.listErr(), m.message, popupInner(popupMedium, width)); lines != nil {
		extra = "\n\n" + strings.Join(lines, "\n")
	}
	return spec.render(m.confirmField, base.view(), width, height, popupMedium, offset, extra)
}

// listRows is how many users show: the panel's body less the filter line,
// the column header and its rule.
func (m usersModel) listRows() int {
	width, height := m.size()
	return max(1, m.listChrome(width).bodyRows(height)-len(m.listHead())-2)
}

// listChrome is the users list panel without its body: its title, status
// and pinned notice.
func (m usersModel) listChrome(width int) panel {
	p := panel{tabs: []string{"Managed users"}, keepLast: true, status: m.messageStatus()}
	if len(m.list.items) > 0 || m.messageErr() == nil {
		// A refresh's notes go in its denial notice, else in a note box.
		p.notice = denialNotice(m.listErr(), clean(m.note), innerWidth(width), m.detailsKey())
	}
	p.note = noteBox(m.note, innerWidth(width))
	return p
}

// listHead is the lines above the users table: the filter, when set.
func (m usersModel) listHead() []string {
	if line := filterLine(m.list.filter, len(m.list.indices()), len(m.list.items)); line != "" {
		return []string{line}
	}
	return nil
}

func (m usersModel) viewList() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := m.listChrome(width)
	p.hints = filterHints(m.list.filter.active)
	if p.hints == nil {
		p.hints = screenHints(screenIDUsers, m.record, "", "", "enter", "c", "e", "a", "K", "x", "/", "R")
	}
	if m.list.loading {
		p.lines = []string{"Loading users..."}
		return p.render(width, height)
	}
	indices := m.list.indices()
	p.right = plural(len(m.list.items), "user")
	p.lines = m.listHead()
	if len(indices) == 0 {
		switch {
		case len(m.list.items) == 0 && isDenial(m.messageErr()):
			p.lines = append(p.lines, "")
			p.lines = append(p.lines, denialNotice(m.listErr(), "Managed users can't be shown.", inner, m.detailsKey())...)
			p.lines = append(p.lines, "", "  Press r to retry.")
		case len(m.list.items) == 0 && m.messageErr() != nil:
			p.lines = append(p.lines, "", "  User list is unavailable. Press r to retry.")
		case len(m.list.items) == 0:
			p.lines = append(p.lines, "", "  No managed users found. Press c to create one.")
		default:
			p.lines = append(p.lines, "", "  No users match this filter. Press / then Escape to clear.")
		}
		return p.render(width, height)
	}
	nameWidth := 16
	for _, i := range indices {
		nameWidth = max(nameWidth, ansi.StringWidth(m.list.items[i].label())+2)
	}
	nameWidth = max(10, min(nameWidth, inner-2-2-7-2-10))
	p.lines = append(p.lines, tableHeader("  "+pad("USERNAME", nameWidth)+"  "+pad("KEYS", 7)+"  CREATED", inner)...)
	start, end := m.list.window(len(indices), m.listRows())
	for row := start; row < end; row++ {
		u := m.list.items[indices[row]]
		count := "Unknown"
		if u.keyCountKnown {
			count = fmt.Sprint(u.keyCount)
		}
		cells := pad(middleTruncate(u.label(), nameWidth), nameWidth) + "  " + pad(count, 7) + "  "
		if row == m.list.cursor {
			p.lines = append(p.lines, cursorRow(cells+u.created, inner))
			continue
		}
		p.lines = append(p.lines, "  "+cells+dimStyle.Render(u.created))
	}
	return p.render(width, height)
}
