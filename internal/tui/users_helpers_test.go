package tui

import "github.com/dcorbell/s3m/internal/model"

// These helpers let the users tests say where the users screens are, and
// what an open dialog holds, without knowing which part of usersModel
// keeps it.

// The places a dialog is open over a users screen. usersModel keeps the
// dialog in its popup, not its mode, so these are the tests' own.
const (
	usersKeyReview     usersMode = 100 + iota // a key change's review, over the keys
	usersKeyDelete                            // deleting a key, over the keys
	usersCreate                               // New user: the name
	usersCreateBuckets                        // New user: the bucket
	usersCreatePerm                           // New user: the permission
	usersCreateReview                         // New user: the review
)

// usersDialogs are the tests' own places.
var usersDialogs = []usersMode{usersKeyReview, usersKeyDelete, usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview}

// wizardModes are the New user wizard's steps as places.
var wizardModes = map[wizardStep]usersMode{stepName: usersCreate, stepBucket: usersCreateBuckets, stepPermission: usersCreatePerm, stepReview: usersCreateReview}

// usersModeOf is where m is: its screen and the dialog open over it.
func usersModeOf(m usersModel) usersMode {
	switch p := m.popup.(type) {
	case keyChange:
		if m.keys.action == keyDelete {
			return usersKeyDelete
		}
		return usersKeyReview
	case newUserWizard:
		return wizardModes[p.step]
	}
	return m.mode
}

// setUsersMode puts m at mode, opening the dialog it names over its
// screen.
func setUsersMode(m *usersModel, mode usersMode) {
	m.popup = nil
	for step, at := range wizardModes {
		if mode == at {
			m.mode = usersList
			w := newNewUserWizard()
			w.step = step
			m.popup = w
			return
		}
	}
	switch mode {
	case usersKeyReview, usersKeyDelete:
		m.mode = usersKeys
		if mode == usersKeyDelete {
			m.keys.action = keyDelete
		} else if m.keys.action == keyDelete {
			m.keys.action = keyDeactivate
		}
		m.popup = keyChange{}
	default:
		m.mode = mode
	}
}

// usersDraft is what the users dialogs hold: the new user's name, the
// grant being added, changed or removed, and the user being deleted.
type usersDraft struct {
	name       string
	bucket     string
	permission model.PermissionLevel // the level chosen
	old        model.PermissionLevel // the level being changed
	action     accessAction
	access     []model.BucketAccess // the user's access once the change applies
	deleteUser string
}

// draftOf is what m's dialogs hold.
func draftOf(m usersModel) usersDraft {
	d := usersDraft{bucket: m.pendingBucket, permission: m.pendingPermission, old: m.pendingOld,
		action: m.pendingAction, access: m.pendingAccess, deleteUser: m.deleteUser}
	if w, ok := m.popup.(newUserWizard); ok {
		d.name, d.bucket, d.permission = w.name.Value(), w.bucket, w.permission
	}
	return d
}

// editUsersDraft changes what m's dialogs hold.
func editUsersDraft(m *usersModel, edit func(d *usersDraft)) {
	d := draftOf(*m)
	edit(&d)
	if w, ok := m.popup.(newUserWizard); ok {
		if d.name != w.name.Value() {
			w.name.SetValue(d.name)
		}
		w.bucket, w.permission = d.bucket, d.permission
		m.popup = w
	} else {
		m.pendingBucket, m.pendingPermission = d.bucket, d.permission
	}
	m.pendingOld, m.pendingAction, m.pendingAccess, m.deleteUser = d.old, d.action, d.access, d.deleteUser
}

// pickerOf is the open bucket picker.
func pickerOf(m usersModel) bucketPicker {
	if w, ok := m.popup.(newUserWizard); ok {
		return w.picker
	}
	return m.picker
}

// editPicker changes the open bucket picker.
func editPicker(m *usersModel, edit func(p *bucketPicker)) {
	if w, ok := m.popup.(newUserWizard); ok {
		edit(&w.picker)
		m.popup = w
		return
	}
	edit(&m.picker)
}

// pickerCursor is the bucket picker's cursor row.
func pickerCursor(m usersModel) int { return pickerOf(m).cursor }

// pickerBuckets is the buckets the bucket picker offers.
func pickerBuckets(m usersModel) []bucketItem { return pickerOf(m).items }

// pickerLoading reports whether the bucket picker is loading.
func pickerLoading(m usersModel) bool { return pickerOf(m).loading }

// pickerRequest is the bucket picker's newest request.
func pickerRequest(m usersModel) uint64 { return uint64(pickerOf(m).load) }

// setPickerBuckets shows buckets in the bucket picker, loaded.
func setPickerBuckets(m *usersModel, buckets ...bucketItem) {
	editPicker(m, func(p *bucketPicker) {
		p.loading = false
		p.items = buckets
	})
}

// setPickerRequest makes id the bucket picker's newest request, for the
// open user's buckets, loading.
func setPickerRequest(m *usersModel, id uint64) {
	_, wizard := m.popup.(newUserWizard)
	editPicker(m, func(p *bucketPicker) {
		p.load = latest(id)
		p.user = m.detailUser
		if wizard {
			p.user = ""
		}
		p.loading = true
	})
}

// fillUsersDialog gives the dialog open over the users screens sample
// answers, and the bucket picker fifty buckets.
func fillUsersDialog(m *usersModel, buckets []bucketItem) {
	editUsersDraft(m, func(d *usersDraft) {
		d.name, d.bucket, d.permission, d.old, d.deleteUser = "sample-user", "example-bucket", model.PermReadWrite, model.PermRead, "sample-user"
		if d.action == "" {
			d.action = accessEdit
		}
	})
	setPickerBuckets(m, buckets...)
}
