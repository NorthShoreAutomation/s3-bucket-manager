package tui

import (
	"context"
	"errors"
	"fmt"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
)

// assignUser is the Access tab's user picker and permission choice.
type assignUser struct {
	users  []userItem // managed users not yet assigned, after the filter
	source []userItem // all of them, before the filter
	filter userFilter
	list   listState
	user   string // the user whose permission is being chosen
	// fromPicker is set when the permission choice is step 2 of assigning
	// a user picked from the list: Esc goes back to the list.
	fromPicker bool
}

// accessSection is a part of the Access tab's list.
type accessSection string

const (
	sectionBucket   accessSection = "bucket"   // the bucket's public access row
	sectionUsers    accessSection = "users"    // the managed users with access
	sectionPrefixes accessSection = "prefixes" // the folders
)

// accessSection is the part of the Access list the cursor is in.
func (o openBucket) accessSection() accessSection {
	switch {
	case o.accessCursor == 0:
		return sectionBucket
	case o.accessCursor <= len(o.prefixes):
		return sectionPrefixes
	}
	return sectionUsers
}

// moveAccessCursor applies a navigation key to the Access cursor (see
// listMove); page is the rows a page moves.
func (o *openBucket) moveAccessCursor(key string, page int) {
	rows := 1 + len(o.prefixes) + len(o.users)
	o.accessCursor, _ = listMove(key, min(o.accessCursor, rows-1), rows, page, true)
}

// setPrefixes replaces the folders, keeping the cursor on the same user,
// or on a folder at the same place.
func (o *openBucket) setPrefixes(prefixes []prefixItem) {
	switch o.accessSection() {
	case sectionUsers:
		o.accessCursor += len(prefixes) - len(o.prefixes)
	case sectionPrefixes:
		o.accessCursor = min(o.accessCursor, len(prefixes))
	}
	o.prefixes = prefixes
}

// cursorRowKind is the kind of Access row under the cursor.
func (m bucketsModel) cursorRowKind() rowKind {
	if m.cursorSection() == sectionUsers {
		return userRow
	}
	return policyRow
}

// cursorSection is the part of the Access list the cursor is in.
func (m bucketsModel) cursorSection() accessSection { return m.open.accessSection() }

// userIndex is the index into the users of the Access cursor.
func (m bucketsModel) userIndex() int { return m.open.accessCursor - 1 - len(m.open.prefixes) }

// prefixIndex is the index into the folders of the Access cursor.
func (m bucketsModel) prefixIndex() int { return m.open.accessCursor - 1 }

// setBucketUsers replaces the users with access, keeping the Access cursor
// on the same row: the bucket, the same folder, or the same user. A removed
// user leaves the cursor on the row that took its place.
func (m *bucketsModel) setBucketUsers(users []bucketUserItem) {
	o := &m.open
	if o.accessSection() != sectionUsers {
		o.users = users
		return
	}
	user := m.userIndex()
	focused := ""
	if user < len(o.users) {
		focused = o.users[user].username
	}
	o.users = users
	if len(users) == 0 {
		o.accessCursor = 0
		return
	}
	user = min(user, len(users)-1)
	for i, u := range users {
		if u.username == focused {
			user = i
		}
	}
	o.accessCursor = 1 + len(o.prefixes) + user
}

// updateAccessMsg handles what is loaded or changed for the Access tab.
func (m bucketsModel) updateAccessMsg(msg tea.Msg) (bucketsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case prefixesLoadedMsg:
		if msg.bucket != m.currentBucketName() || !m.open.prefixLoad.current(msg.request) {
			return m, nil
		}
		m.open.setPrefixes(msg.prefixes)
		m.open.bucket.managedPublic = msg.rootPublic
		m.open.bucket.managedCustomised = msg.rootCustomised
		m.open.bucket.policyKnown = msg.known
		m.open.policyNote = ""
		if msg.policyErr != nil {
			m.open.policyNote = policyUnreadableNote(msg.policyErr)
		}
		m.errs.clear(errPrefixes)
		return m, nil

	case bucketUsersLoadedMsg:
		if msg.bucket != m.currentBucketName() || !m.open.usersLoad.current(msg.request) {
			return m, nil
		}
		m.errs.set(errUsers, msg.err)
		m.open.users = userPermsToItems(msg.users)
		m.open.usersLoading = false
		return m, nil

	case userPickerLoadedMsg:
		if msg.bucket != m.currentBucketName() || m.mode != bucketDetailPickUser {
			return m, nil
		}
		// Filter out users already assigned to this bucket
		assigned := make(map[string]bool, len(m.open.users))
		for _, u := range m.open.users {
			assigned[u.username] = true
		}
		m.assign.users = nil
		for _, u := range msg.items {
			if !assigned[u.name] {
				m.assign.users = append(m.assign.users, u)
			}
		}
		m.loading = false
		m.errs.clear(errPicker)
		m.assign.list = listState{}
		m.assign.source = append([]userItem{}, m.assign.users...)
		m.assign.filter = userFilter{}
		return m, nil

	case bucketAccessUpdatedMsg:
		if !m.mutation.current(msg.task) {
			return m, nil
		}
		m.mutation.finish()
		if msg.bucket != m.currentBucketName() {
			return m, nil
		}
		users := userPermsToItems(msg.users)
		if msg.removed != "" {
			// From the users as they are now, not as they were when the
			// dialog opened: a reload may have landed since.
			users = make([]bucketUserItem, 0, len(m.open.users))
			for _, u := range m.open.users {
				if u.username != msg.removed {
					users = append(users, u)
				}
			}
		}
		m.setBucketUsers(users)
		m.errs.clear(errAccess, errPicker, errUsers, errOther)
		m.setDetailMessage(msg.message)
		m.accessNote, m.accessNoteErr = msg.note, nil
		m.loading = false
		return m, nil
	}
	return m, nil
}

type prefixItem struct {
	prefix   string
	isPublic bool
	// customised: the folder's s3m grant is public but was edited outside s3m.
	customised bool
}

func prefixItemFor(a model.PrefixAccess) prefixItem {
	return prefixItem{prefix: a.Prefix, isPublic: a.IsPublic, customised: a.Customised}
}

type bucketUserItem struct {
	username   string
	permission model.PermissionLevel
}

func userPermsToItems(users []model.UserPermission) []bucketUserItem {
	items := make([]bucketUserItem, len(users))
	for i, u := range users {
		items[i] = bucketUserItem{username: u.Username, permission: u.Permission}
	}
	return items
}

// updateAccess handles a key on the Access tab.
func (m bucketsModel) updateAccess(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	switch msg.String() {
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		m.open.moveAccessCursor(msg.String(), m.browseVisibleRows())
	case "e", "enter":
		if m.cursorSection() == sectionUsers {
			idx := m.userIndex()
			if idx >= 0 && idx < len(m.open.users) {
				m.assign.user = m.open.users[idx].username
				m.assign.fromPicker = false
				m.mode = bucketDetailPickPerm
			}
		} else {
			return m.toggleSelected()
		}
	case "a":
		if m.open.usersLoading {
			return m, nil
		}
		m.mode = bucketDetailPickUser
		m.loading = true
		m.errs.clear(errPicker)
		m.assign.list.cursor = 0
		bucket := m.currentBucketName()
		return m, func() tea.Msg {
			users, err := m.client.ListManagedUsers(context.Background())
			if err != nil {
				return bucketErrorMsg{err: err, kind: errPicker, bucket: bucket}
			}
			items := make([]userItem, len(users))
			for i, u := range users {
				items[i] = userItem{name: u.Name, keyCount: u.KeyCount, created: u.CreateDate.Format("2006-01-02")}
			}
			return userPickerLoadedMsg{bucket: bucket, items: items}
		}
	case "x":
		if m.cursorSection() == sectionUsers && m.userIndex() >= 0 && m.userIndex() < len(m.open.users) {
			return m, m.askRemoveUser()
		}
	}
	return m, nil
}

func (m bucketsModel) updateBucketDetailPickUser(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.assign.source == nil {
		m.assign.source = append([]userItem{}, m.assign.users...)
	}
	if msg.String() == "esc" && !m.assign.filter.active && m.assign.filter.query != "" {
		m.assign.filter.active = true
	}
	if m.assign.filter.key(msg) {
		m.assign.users = nil
		for _, item := range m.assign.source {
			if m.assign.filter.matches(item.name) {
				m.assign.users = append(m.assign.users, item)
			}
		}
		m.assign.list = listState{}
		return m, nil
	}
	if m.assign.list.move(msg.String(), len(m.assign.users), m.pickUserRows()) {
		return m, nil
	}
	switch msg.String() {
	case "enter", "right", "l":
		if len(m.assign.users) > 0 && m.assign.list.cursor < len(m.assign.users) {
			m.assign.user = m.assign.users[m.assign.list.cursor].name
			m.mode = bucketDetailPickPerm
			m.assign.fromPicker = true
		}
	case "esc":
		m.mode = bucketDetail
		m.assign.users = nil
		m.assign.list.cursor = 0
	}
	m.assign.list.clamp(len(m.assign.users), m.pickUserRows())
	return m, nil
}

func (m bucketsModel) updateBucketDetailPickPerm(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if msg.String() == "esc" {
		// Step 2 of assigning goes back to the list; an edit closes.
		m.mode = bucketDetail
		if m.assign.fromPicker {
			m.mode = bucketDetailPickUser
		}
		m.assign.fromPicker = false
		m.assign.user = ""
		return m, nil
	}
	perm, ok := permissionKey(msg.String())
	if !ok {
		return m, nil
	}
	bucket := m.open.bucket
	username := m.assign.user
	old := model.PermissionLevel("")
	for _, u := range m.open.users {
		if u.username == username {
			old = u.permission
		}
	}
	// The rows and level names of the Bucket access review.
	lines := kvBlock([]kv{{"User", clean(username)}, {"Bucket", clean(bucket.name)}, {"Current", permissionLabel(old)}, {"Requested", permissionLabel(perm)}}, popupInner(popupSmall, m.width))
	// A new grant needs a review; changing one a user relies on needs yes.
	spec := confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: lines}
	if old != "" {
		spec = confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: lines}
	}
	m.assign.fromPicker = false
	client := m.client
	return m, m.ask(bucketDetailConfirm, spec, func(ctx context.Context) taskResult {
		access, err := client.GetUserBucketAccess(ctx, username)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess, bucket: bucket.name}
		}
		found := false
		for i := range access {
			if access[i].Bucket == bucket.name {
				access[i].Permission = perm
				found = true
			}
		}
		if !found {
			access = append(access, model.BucketAccess{Bucket: bucket.name, Permission: perm})
		}
		written, err := client.SetUserBucketAccessReport(ctx, username, access)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess, bucket: bucket.name}
		}
		note := ""
		if written.SelfReadOmitted {
			note = selfReadNote(username)
		}
		users, err := client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketErrorMsg{err: &annotatedError{prefix: "Access saved; refresh failed: ", err: err}, kind: errAccess, bucket: bucket.name, note: note}
		}
		return bucketAccessUpdatedMsg{bucket: bucket.name, users: users, message: fmt.Sprintf("Applied %s access for %s", perm, username), note: note}
	})
}

// askRemoveUser asks for yes before removing the access of the user under
// the Access cursor.
func (m *bucketsModel) askRemoveUser() tea.Cmd {
	idx := m.userIndex()
	if idx < 0 || idx >= len(m.open.users) {
		return nil
	}
	bucket, username, client := m.open.bucket, m.open.users[idx].username, m.client
	spec := confirmSpec{tier: confirm.TypeYes, title: "Remove access", action: "Remove access", lines: []string{
		"Remove " + m.open.users[idx].label() + "'s access to " + clean("s3://"+bucket.name) + "?",
		"They can be given access again later."}}
	return m.ask(bucketDetailConfirmRemoveUser, spec, func(ctx context.Context) taskResult {
		// Get user's full access, remove entry for this bucket
		access, err := client.GetUserBucketAccess(ctx, username)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess}
		}
		updated := make([]model.BucketAccess, 0, len(access))
		for _, a := range access {
			if a.Bucket != bucket.name {
				updated = append(updated, a)
			}
		}
		written, err := client.SetUserBucketAccessReport(ctx, username, updated)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess}
		}
		note := ""
		if written.SelfReadOmitted {
			note = selfReadNote(username)
		}
		return bucketAccessUpdatedMsg{bucket: bucket.name, message: fmt.Sprintf("Removed %s access to %s", username, bucket.name), removed: username, note: note}
	})
}

func (m bucketsModel) toggleSelected() (bucketsModel, tea.Cmd) {
	bucket := m.open.bucket
	if !bucket.policyKnown && m.open.policyNote != "" {
		m.errs.set(errAccess, plainError("The bucket policy isn't readable with these credentials, so public access can't be changed."))
		return m, nil
	}
	if !bucket.policyKnown {
		m.errs.set(errAccess, errors.New("public policy is unknown; refresh Access before editing"))
		return m, nil
	}
	prefix := ""
	current := bucket.managedPublic
	if m.cursorSection() == sectionPrefixes {
		idx := m.prefixIndex()
		if idx < 0 || idx >= len(m.open.prefixes) {
			return m, nil
		}
		prefix = m.open.prefixes[idx].prefix
		current = m.open.prefixes[idx].isPublic
	}
	action, title := "Add managed public read grant", "Make public"
	if current {
		action, title = "Remove managed public read grant", "Make private"
	}
	question := fmt.Sprintf("%s for s3://%s/%s? This changes the bucket policy and public settings. Other grants may still apply.", action, bucket.name, prefix)
	client := m.client
	return m, m.ask(bucketDetailConfirm, confirmSpec{tier: confirm.TypeYes, title: title, action: title, lines: []string{clean(question)}}, func(ctx context.Context) taskResult {
		var err error
		removed := true
		if current {
			removed, err = client.RemovePublicGrant(ctx, bucket.name, prefix, bucket.region)
		} else {
			err = client.SetPrefixPublic(ctx, bucket.name, prefix, bucket.region)
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess, bucket: bucket.name}
		}
		if !removed {
			return operationDoneMsg{message: fmt.Sprintf("No s3m public grant existed for s3://%s/%s; nothing changed.", bucket.name, prefix), bucket: bucket.name}
		}
		return operationDoneMsg{message: "Applied public access change. Refresh Access to inspect current settings.", bucket: bucket.name, caps: []capability{capChangePublic}}
	})
}
