package tui

import (
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/confirm"
)

type bucketErrorMsg struct {
	err            error
	kind           errKind
	bucket, prefix string
	request        uint64 // the read that failed
	task           uint64 // the change, transfer or delete that failed
	// note is shown with an errAccess error: the self-read note of a
	// policy that was saved before a later step failed.
	note string
}

type bucketDeleteCompleteMsg struct {
	message string
	task    uint64
}

// Error kinds, grouped by the view that shows them. errOther is shown
// everywhere.
var (
	listErrorKinds   = []errKind{errBuckets, errDeleteBucket, errOpen}
	filesErrorKinds  = []errKind{errBrowse, errFolder, errFolderCount, errDelete, errTransfer}
	accessErrorKinds = []errKind{errPrefixes, errUsers, errPicker, errAccess}
	// filesMutationKinds clear when the browsed folder changes.
	filesMutationKinds = []errKind{errFolder, errFolderCount, errDelete, errTransfer, errOther}
	// mutationErrorKinds clear when any later change succeeds.
	mutationErrorKinds = []errKind{errCreate, errDeleteBucket, errDelete, errAccess, errFolder, errTransfer, errOther}
	// bucketErrorKinds belong to the open bucket and clear when it changes.
	bucketErrorKinds = append(append(append([]errKind{}, filesErrorKinds...), accessErrorKinds...), errOther)
)

// errorScope lists the error kinds the current view shows.
func (m bucketsModel) errorScope() []errKind {
	var kinds []errKind
	switch m.mode {
	case bucketsList:
		kinds = listErrorKinds
	case bucketsCreate:
		kinds = []errKind{errCreate}
	case bucketsOpenByName:
		kinds = []errKind{errOpen}
	case bucketsConfirmDeleteNonEmpty:
		kinds = []errKind{errDeleteBucket}
	case bucketDetailPickUser:
		kinds = []errKind{errPicker}
	default:
		switch m.open.tab {
		case tabAccess:
			kinds = accessErrorKinds
			// A denied user listing is explained in the Managed users
			// section, so the status line does not repeat it.
			if deniedIAM(m.errs.get(errUsers)) {
				kinds = withoutKind(kinds, errUsers)
			}
		case 2:
			kinds = nil // the Details tab shows only errOther
		default:
			kinds = filesErrorKinds
		}
	}
	return append(append([]errKind{}, kinds...), errOther)
}

// noticeScope is errorScope without the kinds whose denial is explained
// inline where the content would be: a denied folder listing on Files and
// a denied folder or policy read on Access.
func (m bucketsModel) noticeScope() []errKind {
	kinds := m.errorScope()
	if m.mode == bucketDetail {
		switch m.open.tab {
		case tabFiles:
			if isDenial(m.errs.get(errBrowse)) {
				kinds = withoutKind(kinds, errBrowse)
			}
		case 1:
			if isDenial(m.errs.get(errPrefixes)) {
				kinds = withoutKind(kinds, errPrefixes)
			}
		}
	}
	return kinds
}

// visibleError is the error the current screen or dialog shows, if any.
func (m bucketsModel) visibleError() error {
	if m.popup != nil {
		if err, owns := m.popup.details(); owns {
			return err
		}
	}
	if err := m.errs.get(m.errorScope()...); err != nil {
		return err
	}
	if m.mode == bucketsList && m.listEmptyDenied() {
		return m.listDeniedErr
	}
	// Denials explained in a section's own notice, with its details key.
	if m.mode == bucketDetail {
		switch b := m.currentItem(); m.open.tab {
		case tabAccess:
			if err := m.errs.get(errUsers); isDenial(err) {
				return err
			}
		case 2:
			if !b.statsKnown && b.statsChecked && isDenial(b.statsErr) {
				return b.statsErr
			}
		}
	}
	return nil
}

// detailsKey is the key that opens error details on the current screen:
// "!" everywhere, or ctrl+o while a text field has focus and takes "!" as
// a character. ctrl+o always works.
func (m bucketsModel) detailsKey() string {
	if m.textFocused() {
		return "ctrl+o"
	}
	return "!"
}

// textFocused reports whether a text field has focus and takes typed keys.
func (m bucketsModel) textFocused() bool {
	switch {
	case m.filterActive, m.assign.filter.active:
		return true
	case m.popup != nil && m.popup.textFocused():
		return true
	}
	switch m.mode {
	case bucketsCreate, bucketsOpenByName, bucketDetailAddFolder:
		return true
	case bucketsConfirmDeleteNonEmpty, bucketDetailConfirm, bucketDetailDeleteFolder, bucketDetailDeleteSelection, bucketDetailConfirmRemoveUser:
		return m.confirm.spec.tier != confirm.Review
	}
	return false
}

// isDetailsKey reports whether key opens error details where detailsKey is
// the screen's details key; ctrl+o is an alias everywhere.
func isDetailsKey(key, detailsKey string) bool { return key == detailsKey || key == "ctrl+o" }

// detailsFor is the error key k opens the details of, or nil: the error
// of a popup that owns its error, or else the screen's visible error, when
// k is the details key and no change is running. A text field without a
// details key (a filter, open by name) types k instead. The dialog under
// the details scrolls back to its top.
func (m *bucketsModel) detailsFor(k tea.KeyMsg) error {
	var err error
	switch {
	case m.mutation.running:
		return nil
	case m.popup != nil:
		if e, owns := m.popup.details(); owns {
			err = e
		}
	case m.mode == bucketsOpenByName, m.filterActive, m.assign.filter.active:
		return nil
	default:
		err = m.visibleError()
	}
	if err == nil || !isDetailsKey(k.String(), m.detailsKey()) {
		return nil
	}
	m.dialogOffset = 0
	return err
}

func (m bucketsModel) matchesError(msg bucketErrorMsg) bool {
	if msg.task != 0 && !m.ownsTask(msg.task) {
		return false
	}
	// A bucket delete runs from the list, whatever the cursor is on; its
	// task id ties the error to it.
	if msg.bucket != "" && msg.bucket != m.currentBucketName() && msg.kind != errDeleteBucket {
		return false
	}
	switch msg.kind {
	case errFolderCount:
		return m.mode == bucketDetail && msg.prefix == m.files.prefix && m.files.load.current(msg.request)
	case errBrowse:
		return msg.prefix == m.files.prefix && m.files.load.current(msg.request)
	case errPrefixes:
		return m.open.prefixLoad.current(msg.request)
	case errBuckets:
		return m.listLoad.current(msg.request)
	}
	return true
}

// ownsTask reports whether id is the bucket screen's running change,
// transfer or bulk delete.
func (m bucketsModel) ownsTask(id uint64) bool {
	return m.mutation.current(id) || m.transfer.current(id) || m.bulkDelete.current(id)
}

// taskResult is what a task closure returns: a message that takes the
// task's id. A result without the id could never end its task, so the
// closures return this type and a result type without a stamp does not
// compile.
type taskResult interface {
	stamped(id uint64) tea.Msg
}

func (m bucketErrorMsg) stamped(id uint64) tea.Msg          { m.task = id; return m }
func (m operationDoneMsg) stamped(id uint64) tea.Msg        { m.task = id; return m }
func (m browseFolderCreatedMsg) stamped(id uint64) tea.Msg  { m.task = id; return m }
func (m bucketAccessUpdatedMsg) stamped(id uint64) tea.Msg  { m.task = id; return m }
func (m uploadDoneMsg) stamped(id uint64) tea.Msg           { m.task = id; return m }
func (m downloadDoneMsg) stamped(id uint64) tea.Msg         { m.task = id; return m }
func (m bucketDeleteCompleteMsg) stamped(id uint64) tea.Msg { m.task = id; return m }

// withTask stamps the result of run with task id, so the result can only
// end that task. A panic in run is recorded for Run to report (see
// panicGuard).
func withTask(id uint64, run func() taskResult) tea.Cmd {
	return func() tea.Msg {
		defer recordCommandPanic()
		return run().stamped(id)
	}
}
