package tui

// errKind is the kind of work a failure belongs to. Each view shows only
// the kinds that belong to it.
type errKind uint8

const (
	// errOther is a failure reported without a kind; every view shows it.
	errOther errKind = iota

	// Bucket list.
	errBuckets      // ListBuckets
	errDeleteBucket // emptying and deleting a bucket
	errOpen         // the open-by-name dialog
	errCreate       // creating a bucket

	// Files.
	errBrowse      // listing a folder
	errFolder      // creating a folder
	errFolderCount // counting a folder before deleting it
	errDelete      // deleting files or folders
	errTransfer    // an upload or download

	// Access.
	errPrefixes // the folders and their public state
	errUsers    // the users with access
	errPicker   // the user picker
	errAccess   // changing access or public settings
)

// scopedError is a failure recorded under the kind of work that failed.
type scopedError struct {
	kind errKind
	err  error
}

// errorSet holds the current failure of each kind, most recent last.
type errorSet []scopedError

// set records err under kind, replacing any earlier error of that kind. A
// nil err clears the kind. The slice is rebuilt so copies of a model never
// share it.
func (s *errorSet) set(kind errKind, err error) {
	next := make(errorSet, 0, len(*s)+1)
	for _, e := range *s {
		if e.kind != kind {
			next = append(next, e)
		}
	}
	if err != nil {
		next = append(next, scopedError{kind: kind, err: err})
	}
	*s = next
}

// clear forgets the errors of kinds.
func (s *errorSet) clear(kinds ...errKind) {
	for _, kind := range kinds {
		s.set(kind, nil)
	}
}

// latest returns the most recent error among kinds and its kind.
func (s errorSet) latest(kinds ...errKind) (errKind, error) {
	for i := len(s) - 1; i >= 0; i-- {
		for _, kind := range kinds {
			if s[i].kind == kind {
				return kind, s[i].err
			}
		}
	}
	return errOther, nil
}

// get returns the most recent error among kinds, or nil.
func (s errorSet) get(kinds ...errKind) error {
	_, err := s.latest(kinds...)
	return err
}

// last returns the most recent error of any kind, or nil.
func (s errorSet) last() error {
	if len(s) == 0 {
		return nil
	}
	return s[len(s)-1].err
}

// withoutKind returns kinds without drop.
func withoutKind(kinds []errKind, drop errKind) []errKind {
	var out []errKind
	for _, k := range kinds {
		if k != drop {
			out = append(out, k)
		}
	}
	return out
}
