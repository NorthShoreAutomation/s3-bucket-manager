package tui

import "github.com/dcorbell/s3m/internal/model"

// These helpers let the users tests say where the users screens are, and
// what an open dialog holds, without knowing which part of usersModel
// keeps it.

// The places a dialog is open over a users screen. usersModel keeps the
// dialog in its popup, not its mode, so these are the tests' own.
const (
	usersKeyReview           usersMode = 100 + iota // a key change's review, over the keys
	usersKeyDelete                                  // deleting a key, over the keys
	usersCreate                                     // New user: the name
	usersCreateBuckets                              // New user: the bucket
	usersCreatePerm                                 // New user: the permission
	usersCreateReview                               // New user: the review
	usersDetailPickBucket                           // Add bucket access: the bucket
	usersDetailPickPerm                             // Add or change access: the level
	usersDetailReview                               // Add or change access: the review
	usersDetailConfirmRemove                        // Remove access: the review
	usersConfirmDelete                              // deleting a user, over the list
	usersRefreshPolicies                            // refreshing the policies, over the list
)

// usersDialogs are the tests' own places.
var usersDialogs = []usersMode{usersKeyReview, usersKeyDelete, usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview,
	usersDetailPickBucket, usersDetailPickPerm, usersDetailReview, usersDetailConfirmRemove, usersConfirmDelete, usersRefreshPolicies}

// wizardModes are the New user wizard's steps as places.
var wizardModes = map[wizardStep]usersMode{stepName: usersCreate, stepBucket: usersCreateBuckets, stepPermission: usersCreatePerm, stepReview: usersCreateReview}

// usersModeOf is where m is: its screen and the dialog open over it.
func usersModeOf(m usersModel) usersMode {
	switch p := m.popup.(type) {
	case keyChange:
		if p.action == keyDelete {
			return usersKeyDelete
		}
		return usersKeyReview
	case newUserWizard:
		return wizardModes[p.step]
	case accessEdit:
		switch {
		case p.step == editPickBucket:
			return usersDetailPickBucket
		case p.step == editPickPermission:
			return usersDetailPickPerm
		case p.action == editRemove:
			return usersDetailConfirmRemove
		}
		return usersDetailReview
	case deleteUser:
		return usersConfirmDelete
	case refreshPolicies:
		return usersRefreshPolicies
	}
	return m.mode
}

// setUsersMode puts m at mode, opening the dialog it names over its
// screen.
func setUsersMode(m *usersModel, mode usersMode) {
	change, _ := m.popup.(keyChange)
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
		// The change already open stays; otherwise it is to the key
		// under the cursor.
		m.mode = usersKeys
		if change.target == (model.AccessKey{}) && m.keys.cursor < len(m.keys.items) {
			change.target = m.keys.items[m.keys.cursor]
		}
		if mode == usersKeyDelete {
			change.action = keyDelete
		} else if change.action == keyDelete || change.action == "" {
			change.action = keyDeactivate
		}
		m.popup = keyChange{action: change.action, target: change.target}
	case usersDetailPickBucket:
		m.mode = usersDetail
		m.popup = accessEdit{action: editAdd, step: editPickBucket}
	case usersDetailPickPerm:
		m.mode = usersDetail
		m.popup = accessEdit{action: editChange, step: editPickPermission}
	case usersDetailReview:
		m.mode = usersDetail
		m.popup = accessEdit{action: editChange, step: editReview}
	case usersDetailConfirmRemove:
		m.mode = usersDetail
		m.popup = accessEdit{action: editRemove, step: editReview}
	case usersConfirmDelete:
		m.mode = usersList
		m.popup = deleteUser{}
	case usersRefreshPolicies:
		m.mode = usersList
		m.popup = refreshPolicies{}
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
	action     editAction
	access     []model.BucketAccess // the user's access once the change applies
	deleteUser string
}

// draftOf is what m's dialogs hold.
func draftOf(m usersModel) usersDraft {
	var d usersDraft
	switch p := m.popup.(type) {
	case deleteUser:
		d.deleteUser = p.user
	case newUserWizard:
		d.name, d.bucket, d.permission = p.name.Value(), p.bucket, p.permission
	case accessEdit:
		d.bucket, d.permission, d.old, d.action, d.access = p.bucket, p.permission, p.old, p.action, p.access
	}
	return d
}

// editUsersDraft changes what m's dialogs hold.
func editUsersDraft(m *usersModel, edit func(d *usersDraft)) {
	d := draftOf(*m)
	edit(&d)
	switch p := m.popup.(type) {
	case newUserWizard:
		if d.name != p.name.Value() {
			p.name.SetValue(d.name)
		}
		p.bucket, p.permission = d.bucket, d.permission
		m.popup = p
	case accessEdit:
		p.bucket, p.permission, p.old, p.action, p.access = d.bucket, d.permission, d.old, d.action, d.access
		m.popup = p
	case deleteUser:
		p.user = d.deleteUser
		m.popup = p
	}
}

// keyChangeOf is the open key change.
func keyChangeOf(m usersModel) keyChange {
	c, _ := m.popup.(keyChange)
	return c
}

// editKeyChange changes the open key change.
func editKeyChange(m *usersModel, edit func(c *keyChange)) {
	if c, ok := m.popup.(keyChange); ok {
		edit(&c)
		m.popup = c
	}
}

// pickerOf is the open bucket picker.
func pickerOf(m usersModel) bucketPicker {
	switch p := m.popup.(type) {
	case newUserWizard:
		return p.picker
	case accessEdit:
		return p.picker
	}
	return bucketPicker{}
}

// editPicker changes the open bucket picker.
func editPicker(m *usersModel, edit func(p *bucketPicker)) {
	switch p := m.popup.(type) {
	case newUserWizard:
		edit(&p.picker)
		m.popup = p
	case accessEdit:
		edit(&p.picker)
		m.popup = p
	}
}

// pickerCursor is the bucket picker's cursor row.
func pickerCursor(m usersModel) int { return pickerOf(m).cursor }

// pickerBuckets is the buckets the bucket picker offers.
func pickerBuckets(m usersModel) []bucketItem { return pickerOf(m).items }

// pickerBusy reports whether the bucket picker's own list is loading.
func pickerBusy(m usersModel) bool { return pickerOf(m).loading }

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
		p.user = m.detail.user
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
	})
	setPickerBuckets(m, buckets...)
}
