package tui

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
