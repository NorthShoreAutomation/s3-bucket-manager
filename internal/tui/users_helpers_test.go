package tui

import "github.com/dcorbell/s3m/internal/model"

// These helpers let the users tests say where the users screens are, and
// what an open dialog holds, without knowing which part of usersModel
// keeps it.

// The places a dialog is open over a users screen. usersModel keeps the
// dialog in its popup, not its mode, so these are the tests' own.
const (
	usersKeyReview usersMode = 100 + iota // a key change's review, over the keys
	usersKeyDelete                        // deleting a key, over the keys
)

// usersDialogs are the tests' own places.
var usersDialogs = []usersMode{usersKeyReview, usersKeyDelete}

// usersModeOf is where m is: its screen and the dialog open over it.
func usersModeOf(m usersModel) usersMode {
	switch m.popup.(type) {
	case keyChange:
		if m.keys.action == keyDelete {
			return usersKeyDelete
		}
		return usersKeyReview
	}
	return m.mode
}

// setUsersMode puts m at mode, opening the dialog it names over its
// screen.
func setUsersMode(m *usersModel, mode usersMode) {
	m.popup = nil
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
	return usersDraft{name: m.nameInput.Value(), bucket: m.pendingBucket, permission: m.pendingPermission, old: m.pendingOld,
		action: m.pendingAction, access: m.pendingAccess, deleteUser: m.deleteUser}
}

// editUsersDraft changes what m's dialogs hold.
func editUsersDraft(m *usersModel, edit func(d *usersDraft)) {
	d := draftOf(*m)
	edit(&d)
	if d.name != m.nameInput.Value() {
		m.nameInput.SetValue(d.name)
	}
	m.pendingBucket, m.pendingPermission, m.pendingOld = d.bucket, d.permission, d.old
	m.pendingAction, m.pendingAccess, m.deleteUser = d.action, d.access, d.deleteUser
}

// pickerCursor is the bucket picker's cursor row.
func pickerCursor(m usersModel) int { return m.picker.cursor }

// pickerBuckets is the buckets the bucket picker offers.
func pickerBuckets(m usersModel) []bucketItem { return m.picker.items }

// pickerLoading reports whether the bucket picker is loading.
func pickerLoading(m usersModel) bool { return m.picker.loading }

// pickerRequest is the bucket picker's newest request.
func pickerRequest(m usersModel) uint64 { return uint64(m.picker.load) }

// setPickerBuckets shows buckets in the bucket picker, loaded.
func setPickerBuckets(m *usersModel, buckets ...bucketItem) {
	m.picker.loading = false
	m.picker.items = buckets
}

// setPickerRequest makes id the bucket picker's newest request, for the
// open user's buckets, loading.
func setPickerRequest(m *usersModel, id uint64) {
	m.picker.load = latest(id)
	m.picker.user = m.detailUser
	m.picker.loading = true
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
