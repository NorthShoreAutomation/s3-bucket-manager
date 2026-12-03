package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
)

// editAction is the change an accessEdit makes to a user's bucket access.
type editAction int

const (
	editAdd    editAction = iota // grant a bucket the user has no access to
	editChange                   // change the level of a grant
	editRemove                   // remove a grant
)

// editStep is where an accessEdit is.
type editStep int

const (
	editPickBucket     editStep = iota // Add: choose the bucket
	editPickPermission                 // choose the level
	editReview                         // confirm the change
)

// accessEdit is Add bucket access, Change access or Remove access, over a
// user's bucket access. Add picks a bucket then a level, Change picks a
// level, and each ends in a confirmation.
type accessEdit struct {
	action     editAction
	step       editStep
	picker     bucketPicker // Add's buckets
	bucket     string
	old        model.PermissionLevel // the grant's level now; "" when adding
	permission model.PermissionLevel // the level chosen
	access     []model.BucketAccess  // the user's access once the change applies
	offset     int
}

// addAccess opens Add bucket access for the open user, loading the
// buckets to pick from. An earlier picker's failure is cleared.
func (m *usersModel) addAccess() tea.Cmd {
	m.errs.clear(errUserPicker)
	e := accessEdit{action: editAdd, step: editPickBucket}
	cmd := e.picker.start(*m, m.detail.user)
	m.popup = e
	return cmd
}

// goTo moves to step, scrolled to the top.
func (e *accessEdit) goTo(step editStep) {
	e.step = step
	e.offset = 0
}

// who is whom the bucket picker picks for.
func (e accessEdit) who(m usersModel) string { return "For " + clean(m.detail.user) }

func (e accessEdit) update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd) {
	if e.step != editPickBucket && m.pageKey(&e.offset, msg) {
		return e, nil
	}
	switch e.step {
	case editPickBucket:
		if e.picker.key(msg, m.pickerRows(e.picker, e.who(*m), nil)) {
			return e, nil
		}
		switch msg.String() {
		case "enter":
			if b, ok := e.picker.selected(); ok && !e.picker.loading {
				e.bucket, e.old = b.name, ""
				e.goTo(editPickPermission)
			}
		case "esc":
			return nil, nil
		case "r":
			return e, e.picker.start(*m, m.detail.user)
		}
	case editPickPermission:
		if msg.String() == "esc" {
			if e.action != editAdd {
				return nil, nil
			}
			e.goTo(editPickBucket)
			return e, nil
		}
		if p, ok := permissionKey(msg.String()); ok {
			e.permission = p
			e.access = append(copyAccessWithout(m.detail.items, e.bucket), model.BucketAccess{Bucket: e.bucket, Permission: p})
			e.goTo(editReview)
			return e, m.confirmField.start()
		}
	case editReview:
		result, typed := e.confirmSpec(*m).handle(&m.confirmField, msg)
		switch result {
		case confirmCancelled:
			return nil, nil
		case confirmOpen:
			return e, typed
		}
		ctx, id := m.mutation.start()
		client, username, access := m.client, m.detail.user, append([]model.BucketAccess(nil), e.access...)
		return e, func() tea.Msg {
			written, err := client.SetUserBucketAccessReport(ctx, username, access)
			note := ""
			if written.SelfReadOmitted {
				note = selfReadNote(username)
			}
			return usersResultMsg{id: id, kind: resultPermission, username: username, access: access, message: "Permissions updated.", note: note, err: err}
		}
	}
	return e, nil
}

// applyBuckets shows the picker's list, without the buckets the user has.
func (e accessEdit) applyBuckets(m *usersModel, r usersResultMsg) usersPopup {
	if e.step == editPickBucket && e.picker.accepts(r) {
		m.errs.set(errUserPicker, r.err)
		e.picker.apply(r, m.detail.items, "")
	}
	return e
}

// confirmSpec is the review the change needs: adding is safe, so a review
// is enough; changing or removing needs yes.
func (e accessEdit) confirmSpec(m usersModel) confirmSpec {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	rows := []kv{{"User", clean(m.detail.user)}, {"Bucket", clean(e.bucket)}, {"Current", permissionLabel(e.old)}}
	if e.action == editRemove {
		rows = append(rows, kv{"Requested", "Remove bucket access"})
		return confirmSpec{tier: confirm.TypeYes, title: "Remove access", action: "Remove access", lines: kvBlock(rows, inner)}
	}
	lines := kvBlock(append(rows, kv{"Requested", permissionLabel(e.permission)}), inner)
	if e.action == editAdd {
		return confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: lines}
	}
	return confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: lines}
}

// view draws the edit over the user's bucket access.
func (e accessEdit) view(m usersModel) string {
	width, height := m.size()
	base := m
	base.popup = nil
	return e.frame(m).render(base.view(), width, height)
}

func (e accessEdit) frame(m usersModel) popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	switch {
	case e.step == editReview:
		f := e.confirmSpec(m).frame(m.confirmField, popupMedium, e.offset, m.detailExtra())
		if m.mutation.running {
			f.hints = cancelWaitHints
		}
		return f
	case e.action == editAdd:
		// Add bucket access: step 1 picks a bucket from a filtered list,
		// step 2 chooses the permission, in the same popup.
		f := popupFrame{title: "Add bucket access", step: 1, steps: 2, size: popupMedium, keepLast: true, cursor: -1}
		if e.step == editPickPermission {
			f.step = 2
			f.lines = permissionPicker(m.detail.user, e.bucket, "", "", inner)
			f.hints = permissionHints
			return f
		}
		f.lines = m.pickerLines(e.picker, e.who(m), nil, m.detail.loading)
		f.hints = m.pickerHints(e.picker, m.detail.loading)
		return f
	}
	return popupFrame{title: "Change access", size: popupMedium, keepLast: true, cursor: -1, offset: e.offset,
		lines: permissionPicker(m.detail.user, e.bucket, e.old, "", inner), hints: permissionHints}
}

func (e accessEdit) visibleError(m usersModel) error {
	switch e.step {
	case editPickBucket:
		if err := m.errs.get(errUserPicker); err != nil {
			return err
		}
	case editReview:
		return detailsOf(m.detailErr())
	}
	return nil
}

func (e accessEdit) typing(m usersModel) bool {
	switch e.step {
	case editPickBucket:
		return e.picker.filter.active
	case editReview:
		return e.confirmSpec(m).tier != confirm.Review
	}
	return false
}

func copyAccessWithout(access []model.BucketAccess, bucket string) []model.BucketAccess {
	var out []model.BucketAccess
	for _, a := range access {
		if a.Bucket != bucket {
			out = append(out, a)
		}
	}
	return out
}
