package tui

import (
	"sync/atomic"
)

type bucketErrorMsg struct {
	err                  error
	kind, bucket, prefix string
	request              uint64
}

type bucketDeleteCompleteMsg struct{ message string }

// scopedError is a failure recorded under the kind of work that failed.
// Each view shows only the kinds that belong to it.
type scopedError struct {
	kind string
	err  error
}

// Error kinds, grouped by the view that shows them. "other" covers a failure
// sent without a kind and is shown everywhere.
var (
	listErrorKinds    = []string{"buckets", "delete-bucket", "open"}
	filesErrorKinds   = []string{"browse", "folder", "folder-count", "delete", "transfer", "prefix"}
	accessErrorKinds  = []string{"prefixes", "users", "picker", "access"}
	detailsErrorKinds = []string{"metadata"}
	// filesMutationKinds clear when the browsed folder changes.
	filesMutationKinds = []string{"folder", "folder-count", "delete", "transfer", "prefix", "other"}
	// mutationErrorKinds clear when any later change succeeds.
	mutationErrorKinds = []string{"create", "delete-bucket", "delete", "access", "folder", "prefix", "transfer", "other"}
	// bucketErrorKinds belong to the open bucket and clear when it changes.
	bucketErrorKinds = append(append(append(append([]string{}, filesErrorKinds...), accessErrorKinds...), detailsErrorKinds...), "other")
)

// setError records err under kind, replacing any earlier error of that kind.
// A nil err clears the kind. The slice is rebuilt so copies of the model
// never share it.
func (m *bucketsModel) setError(kind string, err error) {
	next := make([]scopedError, 0, len(m.errs)+1)
	for _, e := range m.errs {
		if e.kind != kind {
			next = append(next, e)
		}
	}
	if err != nil {
		next = append(next, scopedError{kind: kind, err: err})
	}
	m.errs = next
}

func (m *bucketsModel) clearError(kinds ...string) {
	for _, kind := range kinds {
		m.setError(kind, nil)
	}
}

// errorFor returns the most recent error among kinds, or nil.
func (m bucketsModel) errorFor(kinds ...string) error {
	_, err := m.latestError(kinds...)
	return err
}

// latestError returns the most recent error among kinds and its kind.
func (m bucketsModel) latestError(kinds ...string) (string, error) {
	for i := len(m.errs) - 1; i >= 0; i-- {
		for _, kind := range kinds {
			if m.errs[i].kind == kind {
				return kind, m.errs[i].err
			}
		}
	}
	return "", nil
}

// anyError returns the most recent error of any kind, or nil.
func (m bucketsModel) anyError() error {
	if len(m.errs) == 0 {
		return nil
	}
	return m.errs[len(m.errs)-1].err
}

// errorScope lists the error kinds the current view shows.
func (m bucketsModel) errorScope() []string {
	var kinds []string
	switch m.mode {
	case bucketsList:
		kinds = listErrorKinds
	case bucketsCreate:
		kinds = []string{"create"}
	case bucketsOpenByName:
		kinds = []string{"open"}
	case bucketsTypeDelete, bucketsConfirmDelete, bucketsConfirmDeleteNonEmpty:
		kinds = []string{"delete-bucket"}
	case bucketDetailPickUser:
		kinds = []string{"picker"}
	default:
		switch m.detailTab {
		case 1:
			kinds = accessErrorKinds
			// A denied user listing is explained in the Managed users
			// section, so the status line does not repeat it.
			if deniedIAM(m.errorFor("users")) {
				kinds = withoutKind(kinds, "users")
			}
		case 2:
			kinds = detailsErrorKinds
		default:
			kinds = filesErrorKinds
		}
	}
	return append(append([]string{}, kinds...), "other")
}

// noticeScope is errorScope without the kinds whose denial is explained
// inline where the content would be: a denied folder listing on Files and
// a denied folder or policy read on Access.
func (m bucketsModel) noticeScope() []string {
	kinds := m.errorScope()
	if m.mode == bucketDetail {
		switch m.detailTab {
		case 0:
			if isDenial(m.errorFor("browse")) {
				kinds = withoutKind(kinds, "browse")
			}
		case 1:
			if isDenial(m.errorFor("prefixes")) {
				kinds = withoutKind(kinds, "prefixes")
			}
		}
	}
	return kinds
}

// visibleError is the error the current screen or dialog shows, if any.
func (m bucketsModel) visibleError() error {
	switch {
	case m.inspectText != "", m.showFilePicker:
		return nil
	case m.transferReview != nil:
		return m.transferReview.err
	case m.share != nil:
		return m.share.err
	case m.urlUpload != nil:
		if m.urlUpload.phase == urlUploadPhaseInput {
			return m.urlUpload.inputErr
		}
		return nil
	}
	return m.errorFor(m.errorScope()...)
}

// detailsKey is the key that opens error details on the current screen:
// "e" where it is free, "E" where e already edits, and ctrl+o while a text
// field takes typed letters.
func (m bucketsModel) detailsKey() string {
	switch {
	case m.transferReview != nil:
		if m.transferReview.editing {
			return "ctrl+o"
		}
		return "e"
	case m.share != nil:
		return "e"
	case m.urlUpload != nil:
		return "ctrl+o"
	}
	switch m.mode {
	case bucketsList, bucketsConfirmDelete, bucketDetailPickUser, bucketDetailPickPerm, bucketDetailConfirmRemoveUser:
		return "e"
	case bucketDetail:
		if m.detailTab == 1 {
			return "E"
		}
		return "e"
	}
	return "ctrl+o"
}

// openErrorDetails shows the raw error behind the visible error line.
func (m *bucketsModel) openErrorDetails(err error) {
	m.inspectTitle = "Error details"
	m.inspectText = errorDetails(err)
	m.dialogOffset = 0
}

func nextRequest(counter *atomic.Uint64) uint64 {
	if counter == nil {
		return 0
	}
	return counter.Add(1)
}

func currentRequest(counter *atomic.Uint64, request uint64) bool {
	return request == 0 || counter != nil && counter.Load() == request
}

func (m bucketsModel) matchesError(msg bucketErrorMsg) bool {
	if msg.bucket != "" && msg.bucket != m.currentBucketName() {
		return false
	}
	switch msg.kind {
	case "folder-count":
		return m.mode == bucketDetail && msg.prefix == m.browsePrefix && currentRequest(m.browseRequests, msg.request)
	case "browse":
		return msg.prefix == m.browsePrefix && currentRequest(m.browseRequests, msg.request)
	case "prefixes":
		return currentRequest(m.prefixRequests, msg.request)
	case "buckets":
		return currentRequest(m.listRequests, msg.request)
	}
	return true
}

func withoutKind(kinds []string, drop string) []string {
	var out []string
	for _, k := range kinds {
		if k != drop {
			out = append(out, k)
		}
	}
	return out
}
