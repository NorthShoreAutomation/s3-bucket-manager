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
	"github.com/dcorbell/s3m/internal/model"
)

type userItem struct {
	name          string
	keyCount      int
	created       string
	keyCountKnown bool
}

type usersMode int

const (
	usersList usersMode = iota
	usersCreate
	usersCreateBuckets
	usersCreatePerm
	usersConfirmDelete
	usersShowCreds
	usersDetail
	usersDetailPickBucket
	usersDetailPickPerm
	usersDetailConfirmRemove
	usersCreateReview
	usersDetailReview
	usersKeys
	usersKeyReview
	usersKeyDelete
	usersRefreshPolicies
)

// usersResultMsg belongs to the users model even when another screen is visible.
// The request and username stop old reads from replacing a newer resource.
// usersResult is the work a usersResultMsg reports.
type usersResult string

const (
	resultList       usersResult = "list"       // the users list
	resultAccess     usersResult = "access"     // a user's bucket access
	resultKeys       usersResult = "keys"       // a user's access keys
	resultBuckets    usersResult = "buckets"    // the bucket picker's buckets
	resultPermission usersResult = "permission" // a changed grant
	resultCreate     usersResult = "create"     // a new user and its key
	resultNewKey     usersResult = "new-key"    // a new key for a user
	resultKeyChange  usersResult = "key-change" // an activated, deactivated or deleted key
	resultRefresh    usersResult = "refresh"    // rewritten s3m policies
	resultDelete     usersResult = "delete"     // a deleted user
)

// accessAction is the change the bucket-access dialogs make.
type accessAction string

const (
	accessAdd    accessAction = "add"
	accessEdit   accessAction = "edit"
	accessRemove accessAction = "remove"
)

// keyAction is the change the access-key dialogs make. Its text is shown
// in the review.
type keyAction string

const (
	keyCreate     keyAction = "create"
	keyActivate   keyAction = "activate"
	keyDeactivate keyAction = "deactivate"
	keyDelete     keyAction = "delete"
)

type usersResultMsg struct {
	id       uint64
	kind     usersResult
	username string
	items    []userItem
	buckets  []bucketItem
	access   []model.BucketAccess
	keys     []model.AccessKey
	key      *model.AccessKey
	message  string
	count    int      // users updated, for "refresh"
	notes    string   // sentences added to the result line, for "refresh"
	note     string   // the self-read note, for "create", "permission" and "refresh"
	skipped  []string // users the refresh could not update, for "refresh"
	err      error
}

type userFilter struct {
	query  string
	active bool
}

func (f *userFilter) key(msg tea.KeyMsg) bool {
	if !f.active {
		if msg.String() == "/" {
			f.active = true
			return true
		}
		return false
	}
	switch msg.String() {
	case "esc":
		f.query = ""
		f.active = false
	case "enter":
		f.active = false
	case "backspace", "ctrl+h":
		r := []rune(f.query)
		if len(r) > 0 {
			f.query = string(r[:len(r)-1])
		}
	case "up", "down", "pgup", "pgdown", "home", "end":
		return false
	default:
		switch msg.Type {
		case tea.KeyRunes:
			f.query += string(msg.Runes)
		case tea.KeySpace:
			f.query += " "
		}
	}
	return true
}
func (f userFilter) matches(name string) bool {
	return strings.Contains(strings.ToLower(name), strings.ToLower(f.query))
}
func (f userFilter) view(count, total int) string {
	if f.query != "" || f.active {
		return fmt.Sprintf("Filter: %s  (%d of %d)  esc: clear", clean(f.query), count, total)
	}
	return fmt.Sprintf("%d entries  /: filter", total)
}

type usersModel struct {
	// record is the session access record, shared with App.
	record        *sessionAccess
	client        *awsClient.Client
	items         []userItem
	list          listState
	loading       bool
	width, height int
	mode          usersMode
	nameInput     textinput.Model
	confirmField  confirmField // the typed text of the open confirmation
	// message is the users list status line when it shows no error.
	message string
	// note is a boxed note under the users list (a refresh's self-read
	// note); detailNote is the same under a user's access.
	note, detailNote string
	creds            credentialsModel
	detailUser       string
	detailAccess     []model.BucketAccess
	accessList       listState
	detailLoading    bool
	detailKnown      bool
	// detailMessage is the access and keys status line when it shows no error.
	detailMessage                      string
	availableBuckets                   []bucketItem
	picker                             listState
	pendingBucket                      string
	pendingPermission                  model.PermissionLevel
	pendingAccess                      []model.BucketAccess
	pendingAction                      accessAction
	pendingOld                         model.PermissionLevel
	filter, pickerFilter, detailFilter userFilter
	// The latest read of each list; older results are dropped.
	listLoad, accessLoad, pickerLoad, keyLoad latest
	// mutation is the change on its way; Esc or Ctrl+C asks to cancel it.
	mutation            task
	partialCreate       bool
	deleteUser          string
	keys                []model.AccessKey
	keyList             listState
	keyLoading          bool
	keyListKnown        bool
	keyTarget           model.AccessKey
	keyAction           keyAction
	currentSessionKeyID string
	dialogOffset        int
	// errs holds the failures on the list line (errUserList, errUserAction),
	// the detail line (errUserDetail) and the bucket picker (errUserPicker).
	errs    errorSet
	errView *errorDetailsView // the open error details
	// assignAfterLoad opens the add-bucket picker when the user's access loads.
	assignAfterLoad bool
	// discard asks before Esc drops a typed new user name.
	discard discardPrompt
}

func newUsersModel(client *awsClient.Client) usersModel {
	ni := textinput.New()
	ni.Placeholder = "username"
	ni.CharLimit = 64
	m := usersModel{client: client, nameInput: ni, confirmField: newConfirmField(), loading: true}
	if client != nil {
		m.currentSessionKeyID = client.CurrentAccessKeyID
	}
	return m
}
func (m *usersModel) resetDetailState() {
	m.detailUser = ""
	m.detailAccess = nil
	m.accessList = listState{}
	m.detailLoading = false
	m.detailKnown = false
	m.setDetailMessage("")
	m.pendingBucket = ""
	m.pendingAccess = nil
	m.detailFilter = userFilter{}
}
func (m usersModel) ownsInput() bool {
	return m.errView != nil || m.mutation.running || m.filter.active || m.pickerFilter.active || m.detailFilter.active || (m.mode != usersList && m.mode != usersDetail)
}

// messageErr is the failure on the users list line, or nil.
func (m usersModel) messageErr() error { return unreword(m.errs.get(errUserList, errUserAction)) }

// detailErr is the failure on the access and keys line, or nil.
func (m usersModel) detailErr() error { return m.errs.get(errUserDetail) }

// setMessage shows text on the users list line, replacing any error.
func (m *usersModel) setMessage(text string) {
	m.message = text
	m.note = ""
	m.errs.clear(errUserList, errUserAction)
}

// setMessageError shows err on the users list line, after prefix. Its kind
// is errUserAction.
func (m *usersModel) setMessageError(prefix string, err error) {
	m.setListLineError(errUserAction, prefix, err)
}

func (m *usersModel) setListLineError(kind errKind, prefix string, err error) {
	m.setMessage("")
	if prefix != "" {
		err = reword(prefix+shownLine(err), err)
	}
	m.errs.set(kind, err)
}

// setDetailMessage shows text on the access and keys line, replacing any
// error.
func (m *usersModel) setDetailMessage(text string) {
	m.detailMessage = text
	m.detailNote = ""
	m.errs.clear(errUserDetail)
}

// setDetailError shows err on the access and keys line.
func (m *usersModel) setDetailError(err error) {
	m.detailMessage = ""
	m.detailNote = ""
	m.errs.set(errUserDetail, err)
}

// visibleError is the failure behind the error line the current screen shows.
func (m usersModel) visibleError() error {
	switch m.mode {
	case usersShowCreds:
		return detailsOf(m.creds.saveErr)
	case usersCreateBuckets, usersDetailPickBucket:
		if err := m.errs.get(errUserPicker); err != nil {
			return err
		}
		if m.mode == usersCreateBuckets {
			return detailsOf(m.messageErr())
		}
		return nil
	case usersList, usersCreate, usersCreatePerm, usersCreateReview, usersConfirmDelete, usersRefreshPolicies:
		return detailsOf(m.messageErr())
	case usersDetail, usersDetailReview, usersDetailConfirmRemove, usersKeys, usersKeyReview, usersKeyDelete:
		return detailsOf(m.detailErr())
	}
	return nil
}

// detailsKey opens error details: "!", or ctrl+o while a text field has
// focus and takes "!" as a character.
func (m usersModel) detailsKey() string {
	switch {
	case m.filter.active, m.pickerFilter.active, m.detailFilter.active:
		return "ctrl+o"
	case m.mode == usersCreate, m.mode == usersShowCreds && m.creds.editingPath:
		return "ctrl+o"
	case m.mode == usersConfirmDelete, m.mode == usersRefreshPolicies, m.mode == usersKeyDelete, m.mode == usersKeyReview, m.mode == usersDetailReview, m.mode == usersDetailConfirmRemove:
		if m.confirmSpec().tier != confirm.Review {
			return "ctrl+o"
		}
	}
	return "!"
}

func (m *usersModel) init() tea.Cmd {
	m.loading = true
	id, client := m.listLoad.next(), m.client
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
func (m usersModel) loadAccess() (usersModel, tea.Cmd) {
	m.detailLoading = true
	id, username, client := m.accessLoad.next(), m.detailUser, m.client
	return m, func() tea.Msg {
		access, err := client.GetUserBucketAccess(context.Background(), username)
		return usersResultMsg{id: id, kind: resultAccess, username: username, access: access, err: err}
	}
}
func (m usersModel) loadKeys() (usersModel, tea.Cmd) {
	m.keyLoading = true
	id, username, client := m.keyLoad.next(), m.detailUser, m.client
	return m, func() tea.Msg {
		keys, err := client.ListAccessKeys(context.Background(), username)
		return usersResultMsg{id: id, kind: resultKeys, username: username, keys: keys, err: err}
	}
}
func (m usersModel) loadBucketPicker() (usersModel, tea.Cmd) {
	m.loading = true
	m.picker = listState{}
	m.pickerFilter = userFilter{}
	id, username, client := m.pickerLoad.next(), m.detailUser, m.client
	return m, func() tea.Msg {
		buckets, err := client.ListBuckets(context.Background())
		items := make([]bucketItem, len(buckets))
		for i, b := range buckets {
			items[i] = bucketItem{name: b.Name, region: b.Region}
		}
		return usersResultMsg{id: id, kind: resultBuckets, username: username, buckets: items, err: err}
	}
}

// busy reports whether a change is on its way.
func (m usersModel) busy() bool { return m.mutation.running }

// cancel asks the change on its way to stop.
func (m *usersModel) cancel() { m.mutation.requestCancel() }

func (m usersModel) mutationStatus() string {
	if m.mutation.cancelling {
		return "Cancelling. Waiting for the service result."
	}
	return "Applying. Esc / Ctrl+C: Cancel and wait."
}
func (m usersModel) update(msg tea.Msg) (usersModel, tea.Cmd) {
	previousMode := m.mode
	if key, ok := msg.(tea.KeyMsg); ok && m.errView == nil && !isDetailsKey(key.String(), m.detailsKey()) {
		// An action's denial notice clears on the next key; a denied list
		// stays explained in place of the list.
		if m.mode == usersList && isDenial(m.messageErr()) && len(m.items) > 0 {
			m.setMessage("")
		}
		if (m.mode == usersDetail && m.detailKnown || m.mode == usersKeys && m.keyListKnown) && isDenial(m.detailErr()) {
			m.setDetailMessage("")
		}
	}
	updated, cmd := m.updateContent(msg)
	if updated.mode != previousMode {
		updated.dialogOffset = 0
		updated.discard = discardPrompt{}
	}
	return updated, cmd
}

func (m usersModel) updateContent(msg tea.Msg) (usersModel, tea.Cmd) {
	switch msg := msg.(type) {
	case usersResultMsg:
		return m.applyResult(msg)
	case operationDoneMsg:
		m.setMessage(msg.message)
		m.mode = usersList
		return m.loadUsers()
	case tea.KeyMsg:
		if m.errView != nil {
			if m.errView.update(msg) {
				m.errView = nil
			}
			return m, nil
		}
		if m.mutation.running {
			if msg.String() == "esc" || msg.String() == "ctrl+c" {
				m.cancel()
			}
			return m, nil
		}
		if err := m.visibleError(); err != nil && isDetailsKey(msg.String(), m.detailsKey()) {
			m.errView = newErrorDetails(err)
			return m, nil
		}
		if m.mode != usersList && m.mode != usersDetail && m.mode != usersKeys && m.mode != usersCreateBuckets && m.mode != usersDetailPickBucket && !m.creds.editingPath {
			if msg.String() == "pgdown" {
				m.dialogOffset += max(1, m.height-3)
				return m, nil
			}
			if msg.String() == "pgup" {
				m.dialogOffset = max(0, m.dialogOffset-max(1, m.height-3))
				return m, nil
			}
		}
		switch m.mode {
		case usersList:
			return m.updateList(msg)
		case usersCreate:
			return m.updateCreateName(msg)
		case usersCreateBuckets:
			return m.updateCreateBuckets(msg)
		case usersCreatePerm:
			return m.updateCreatePerm(msg)
		case usersCreateReview:
			return m.updateCreateReview(msg)
		case usersConfirmDelete:
			return m.updateConfirmDelete(msg)
		case usersRefreshPolicies:
			return m.updateRefreshPolicies(msg)
		case usersShowCreds:
			return m.updateShowCreds(msg)
		case usersDetail:
			return m.updateDetail(msg)
		case usersDetailPickBucket:
			return m.updateDetailPickBucket(msg)
		case usersDetailPickPerm:
			return m.updateDetailPickPerm(msg)
		case usersDetailReview, usersDetailConfirmRemove:
			return m.updateDetailConfirmRemove(msg)
		case usersKeys, usersKeyReview, usersKeyDelete:
			return m.updateKeys(msg)
		}
	}
	return m, nil
}
func (m usersModel) applyResult(r usersResultMsg) (usersModel, tea.Cmd) {
	wasCancelled := m.mutation.cancelling
	if wasCancelled && errors.Is(r.err, context.Canceled) {
		var partial *awsClient.PartialUserCreationError
		if !errors.As(r.err, &partial) {
			r.err = &annotatedError{prefix: "Cancellation requested. The service may have completed the request. Refresh before retrying: ", err: r.err}
		}
	}
	switch r.kind {
	case resultList:
		if !m.listLoad.current(r.id) {
			return m, nil
		}
		m.loading = false
		m.replaceUsers(r.items)
		switch {
		case r.err != nil && len(r.items) == 0:
			m.setListLineError(errUserList, "Could not load users: ", r.err)
		case r.err != nil:
			m.setListLineError(errUserList, "Partial user list: ", r.err)
		case m.errs.get(errUserList) != nil:
			m.setMessage("")
		}
	case resultAccess:
		if !m.accessLoad.current(r.id) || r.username != m.detailUser {
			return m, nil
		}
		m.detailLoading = false
		assign := m.assignAfterLoad && m.mode == usersDetail
		m.assignAfterLoad = false
		if errors.Is(r.err, awsClient.ErrCustomisedPolicy) {
			// Read-only: the s3m grants plus the "edit in IAM" note. The
			// client refuses any change to a customised policy.
			m.detailAccess = append([]model.BucketAccess(nil), r.access...)
			m.detailKnown = false
			m.setDetailError(r.err)
		} else if r.err != nil {
			m.setDetailError(r.err)
		} else {
			m.detailAccess = append([]model.BucketAccess(nil), r.access...)
			m.detailKnown = true
			m.setDetailMessage("")
			m.clampDetail()
			if assign {
				m.mode = usersDetailPickBucket
				m.pendingAction = accessAdd
				return m.loadBucketPicker()
			}
		}
	case resultBuckets:
		if !m.pickerLoad.current(r.id) || (m.mode != usersCreateBuckets && m.mode != usersDetailPickBucket) || r.username != m.detailUser {
			return m, nil
		}
		m.loading = false
		m.errs.set(errUserPicker, r.err)
		if r.err != nil {
			m.availableBuckets = nil
		} else {
			m.setAvailableBuckets(r.buckets)
			// Back in the wizard, the bucket chosen before stays chosen.
			if m.mode == usersCreateBuckets && m.pendingBucket != "" {
				for i, idx := range m.bucketIndices() {
					if m.availableBuckets[idx].name == m.pendingBucket {
						m.picker.cursor = i
					}
				}
			}
		}
	case resultPermission:
		if !m.mutation.current(r.id) || r.username != m.detailUser {
			return m, nil
		}
		m.mutation.finish()
		m.detailLoading = false
		if r.err != nil {
			m.setDetailError(r.err)
			return m, nil
		}
		m.detailAccess = append([]model.BucketAccess(nil), r.access...)
		m.detailKnown = true
		m.setDetailMessage(r.message)
		m.detailNote = r.note
		m.pendingAccess = nil
		m.mode = usersDetail
		m.clampDetail()
		return m.loadAccess()
	case resultCreate, resultNewKey:
		if !m.mutation.current(r.id) {
			return m, nil
		}
		m.mutation.finish()
		m.loading = false
		m.keyLoading = false
		if r.err != nil && r.key == nil {
			m.setMessageError("", r.err)
			if r.kind == resultNewKey {
				m.setDetailError(r.err)
			}
			var partial *awsClient.PartialUserCreationError
			m.partialCreate = errors.As(r.err, &partial)
			return m, nil
		}
		if r.key != nil {
			m.creds = newCredentials(r.username, r.key.AccessKeyID, r.key.SecretAccessKey)
			m.creds.returnKeys = r.kind == resultNewKey
			m.creds.note = r.note
			m.mode = usersShowCreds
			m.setMessage("")
			if wasCancelled {
				m.creds.message = "Key creation completed before cancellation. Save this secret."
			}
			if r.err != nil {
				m.creds.saveErr = r.err
			}
		}
	case resultKeys:
		if !m.keyLoad.current(r.id) || r.username != m.detailUser {
			return m, nil
		}
		m.keyLoading = false
		if r.err != nil {
			m.setDetailError(r.err)
			m.keys = nil
			m.keyListKnown = false
		} else {
			m.keys = append([]model.AccessKey(nil), r.keys...)
			m.keyListKnown = true
			m.setDetailMessage("")
			m.keyList.cursor = max(0, min(m.keyList.cursor, len(m.keys)-1))
		}
	case resultKeyChange:
		if !m.mutation.current(r.id) || r.username != m.detailUser {
			return m, nil
		}
		m.mutation.finish()
		if r.err != nil {
			m.setDetailError(r.err)
			return m, nil
		}
		m.mode = usersKeys
		m.setDetailMessage(r.message)
		return m.loadKeys()
	case resultRefresh:
		if !m.mutation.current(r.id) {
			return m, nil
		}
		m.mutation.finish()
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
	case resultDelete:
		if !m.mutation.current(r.id) {
			return m, nil
		}
		m.mutation.finish()
		if r.err != nil {
			m.setMessageError("", r.err)
			return m, nil
		}
		m.setMessage(r.message)
		m.mode = usersList
		return m.loadUsers()
	}
	return m, nil
}
func (m *usersModel) replaceUsers(items []userItem) {
	focused := ""
	indices := m.userIndices()
	if m.list.cursor >= 0 && m.list.cursor < len(indices) {
		focused = m.items[indices[m.list.cursor]].name
	}
	m.items = append([]userItem(nil), items...)
	indices = m.userIndices()
	m.list.cursor = max(0, min(m.list.cursor, len(indices)-1))
	for i, index := range indices {
		if m.items[index].name == focused {
			m.list.cursor = i
			break
		}
	}
}
func (m *usersModel) setAvailableBuckets(items []bucketItem) {
	m.availableBuckets = nil
	assigned := map[string]bool{}
	if m.mode == usersDetailPickBucket {
		for _, a := range m.detailAccess {
			assigned[a.Bucket] = true
		}
	}
	for _, b := range items {
		if !assigned[b.name] {
			m.availableBuckets = append(m.availableBuckets, b)
		}
	}
}
func (m usersModel) userIndices() []int {
	var out []int
	for i, u := range m.items {
		if m.filter.matches(u.name) {
			out = append(out, i)
		}
	}
	return out
}
func (m usersModel) bucketIndices() []int {
	var out []int
	for i, b := range m.availableBuckets {
		if m.pickerFilter.matches(b.name) {
			out = append(out, i)
		}
	}
	return out
}
func (m usersModel) accessIndices() []int {
	var out []int
	for i, a := range m.detailAccess {
		if m.detailFilter.matches(a.Bucket) {
			out = append(out, i)
		}
	}
	return out
}
func (m *usersModel) clampDetail() {
	m.accessList.cursor = max(0, min(m.accessList.cursor, len(m.accessIndices())-1))
}

func (m usersModel) updateList(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.filter.key(msg) {
		m.list = listState{}
		return m, nil
	}
	indices := m.userIndices()
	m.list.move(msg.String(), len(indices), m.listRows())
	switch msg.String() {
	case "esc":
		if m.filter.query != "" {
			m.filter.query = ""
			m.list = listState{}
		}
	case "c":
		m.resetDetailState()
		m.pendingPermission = ""
		m.discard = discardPrompt{}
		m.mode = usersCreate
		m.nameInput.SetValue("")
		m.nameInput.Focus()
		m.partialCreate = false
		m.setMessage("")
		return m, textinput.Blink
	case "r":
		return m.loadUsers()
	case "x":
		if len(indices) > 0 {
			m.deleteUser = m.items[indices[m.list.cursor]].name
			m.mode = usersConfirmDelete
			return m, m.confirmField.start()
		}
	case "R":
		if !m.loading {
			m.mode = usersRefreshPolicies
			m.setMessage("")
			return m, m.confirmField.start()
		}
	case "enter", "right", "l", "e", "a":
		if len(indices) > 0 {
			// a opens the add-bucket picker once the user's current access
			// has loaded, so the new grant never replaces unread access.
			m.assignAfterLoad = msg.String() == "a"
			m.detailUser = m.items[indices[m.list.cursor]].name
			m.accessList = listState{}
			m.detailFilter = userFilter{}
			m.mode = usersDetail
			m.detailAccess = nil
			m.detailKnown = false
			return m.loadAccess()
		}
	case "K":
		if len(indices) > 0 {
			m.detailUser = m.items[indices[m.list.cursor]].name
			m.mode = usersKeys
			return m.loadKeys()
		}
	}
	return m, nil
}
func (m usersModel) updateCreateName(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	// Esc on step 1 cancels the wizard; a typed name asks first.
	if handled, discard := m.discard.key(msg.String(), m.nameInput.Value() != ""); handled {
		if discard {
			m.mode = usersList
			m.nameInput.SetValue("")
			m.pendingBucket, m.pendingPermission = "", ""
			m.setMessage("")
		}
		return m, nil
	}
	switch msg.String() {
	case "enter":
		name := strings.TrimSpace(m.nameInput.Value())
		if name == "" {
			m.setMessageError("", plainError("Enter a username."))
			return m, nil
		}
		m.mode = usersCreateBuckets
		return m.loadBucketPicker()
	default:
		var cmd tea.Cmd
		m.nameInput, cmd = m.nameInput.Update(msg)
		return m, cmd
	}
}
func (m usersModel) updateCreateBuckets(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.pickerFilter.key(msg) {
		m.picker = listState{}
		return m, nil
	}
	indices := m.bucketIndices()
	m.picker.move(msg.String(), len(indices), m.pickerRows())
	switch msg.String() {
	case "enter":
		if !m.loading && len(indices) > 0 {
			m.pendingBucket = m.availableBuckets[indices[m.picker.cursor]].name
			m.mode = usersCreatePerm
		}
	case "esc":
		m.mode = usersCreate
		m.nameInput.Focus()
		return m, textinput.Blink
	case "r":
		return m.loadBucketPicker()
	}
	return m, nil
}
func permissionKey(key string) (model.PermissionLevel, bool) {
	switch key {
	case "1":
		return model.PermRead, true
	case "2":
		return model.PermReadWrite, true
	case "3":
		return model.PermReadWriteDelete, true
	}
	return "", false
}
func (m usersModel) updateCreatePerm(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if msg.String() == "esc" {
		m.mode = usersCreateBuckets
		return m, nil
	}
	if p, ok := permissionKey(msg.String()); ok {
		m.pendingPermission = p
		m.mode = usersCreateReview
	}
	return m, nil
}
func (m usersModel) updateCreateReview(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.mode = usersCreatePerm
	case "enter":
		if m.partialCreate {
			return m, nil
		}
		ctx, id := m.mutation.start()
		client, username, bucket, permission := m.client, strings.TrimSpace(m.nameInput.Value()), m.pendingBucket, m.pendingPermission
		return m, func() tea.Msg {
			key, written, err := client.CreateManagedUserReport(ctx, username, []model.BucketAccess{{Bucket: bucket, Permission: permission}})
			note := ""
			if written.SelfReadOmitted {
				note = awsClient.SelfReadOmittedNote
			}
			return usersResultMsg{id: id, kind: resultCreate, username: username, key: key, note: note, err: err}
		}
	}
	return m, nil
}

// updateRefreshPolicies handles the R review: typing REFRESH and Enter
// re-applies every managed user's current access, which adds self-read.
func (m usersModel) updateRefreshPolicies(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		m.mode = usersList
		return m, nil
	case confirmOpen:
		return m, typed
	}
	ctx, id := m.mutation.start()
	client := m.client
	return m, func() tea.Msg {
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

// updateConfirmDelete deletes the user once their name is typed.
func (m usersModel) updateConfirmDelete(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		m.mode = usersList
		return m, nil
	case confirmOpen:
		return m, typed
	}
	ctx, id := m.mutation.start()
	client, username := m.client, m.deleteUser
	return m, func() tea.Msg {
		err := client.DeleteManagedUser(ctx, username)
		return usersResultMsg{id: id, kind: resultDelete, username: username, message: fmt.Sprintf("Deleted user %q", username), err: err}
	}
}
func (m usersModel) updateDetail(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.detailFilter.key(msg) {
		m.accessList = listState{}
		return m, nil
	}
	indices := m.accessIndices()
	m.accessList.move(msg.String(), len(indices), m.accessRows())
	if m.customisedPolicy() {
		switch msg.String() {
		case "enter", "e", "a", "x":
			return m, nil // the notice says why; s3m never rewrites this policy
		}
	}
	switch msg.String() {
	case "enter", "e":
		if !m.detailLoading && len(indices) > 0 {
			a := m.detailAccess[indices[m.accessList.cursor]]
			m.pendingBucket = a.Bucket
			m.pendingOld = a.Permission
			m.pendingPermission = a.Permission
			m.pendingAction = accessEdit
			m.mode = usersDetailPickPerm
		}
	case "a":
		if !m.detailLoading && (m.detailKnown || m.detailAccess != nil) {
			m.mode = usersDetailPickBucket
			m.pendingAction = accessAdd
			return m.loadBucketPicker()
		}
	case "x":
		if !m.detailLoading && len(indices) > 0 {
			a := m.detailAccess[indices[m.accessList.cursor]]
			m.pendingBucket = a.Bucket
			m.pendingOld = a.Permission
			m.pendingAction = accessRemove
			m.pendingAccess = copyAccessWithout(m.detailAccess, a.Bucket)
			m.mode = usersDetailConfirmRemove
			return m, m.confirmField.start()
		}
	case "r":
		return m.loadAccess()
	case "K":
		m.mode = usersKeys
		return m.loadKeys()
	case "esc", "left", "h":
		m.mode = usersList
		m.resetDetailState()
	}
	return m, nil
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
func (m usersModel) updateDetailPickBucket(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.pickerFilter.key(msg) {
		m.picker = listState{}
		return m, nil
	}
	indices := m.bucketIndices()
	m.picker.move(msg.String(), len(indices), m.pickerRows())
	switch msg.String() {
	case "enter":
		if !m.loading && len(indices) > 0 {
			m.pendingBucket = m.availableBuckets[indices[m.picker.cursor]].name
			m.pendingOld = ""
			m.pendingAction = accessAdd
			m.mode = usersDetailPickPerm
		}
	case "esc":
		m.mode = usersDetail
	case "r":
		return m.loadBucketPicker()
	}
	return m, nil
}
func (m usersModel) updateDetailPickPerm(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if msg.String() == "esc" {
		if m.pendingAction == accessAdd {
			m.mode = usersDetailPickBucket
		} else {
			m.mode = usersDetail
		}
		return m, nil
	}
	if p, ok := permissionKey(msg.String()); ok {
		m.pendingPermission = p
		m.pendingAccess = copyAccessWithout(m.detailAccess, m.pendingBucket)
		m.pendingAccess = append(m.pendingAccess, model.BucketAccess{Bucket: m.pendingBucket, Permission: p})
		m.mode = usersDetailReview
		return m, m.confirmField.start()
	}
	return m, nil
}
func (m usersModel) updateDetailConfirmRemove(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		m.pendingAccess = nil
		m.mode = usersDetail
		return m, nil
	case confirmOpen:
		return m, typed
	case confirmAccepted:
		ctx, id := m.mutation.start()
		client, username, access := m.client, m.detailUser, append([]model.BucketAccess(nil), m.pendingAccess...)
		return m, func() tea.Msg {
			written, err := client.SetUserBucketAccessReport(ctx, username, access)
			note := ""
			if written.SelfReadOmitted {
				note = selfReadNote(username)
			}
			return usersResultMsg{id: id, kind: resultPermission, username: username, access: access, message: "Permissions updated.", note: note, err: err}
		}
	}
	return m, nil
}

func (m usersModel) updateKeys(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.mode == usersKeys {
		m.keyList.move(msg.String(), len(m.keys), m.keyRows())
		switch msg.String() {
		case "esc", "left", "h":
			m.mode = usersDetail
			return m, nil
		case "r":
			return m.loadKeys()
		case "c":
			if m.keyLoading {
				return m, nil
			}
			if !m.keyListKnown {
				m.setDetailError(plainError("Key count is unknown. Refresh the key list before creating a key."))
				return m, nil
			}
			if len(m.keys) >= 2 {
				m.setDetailError(plainError("Two keys already exist. Deactivate and delete an unused key before creating another."))
				return m, nil
			}
			m.keyAction = keyCreate
			m.mode = usersKeyReview
			return m, m.confirmField.start()
		case "x", "t":
			if m.keyLoading || len(m.keys) == 0 {
				return m, nil
			}
			m.keyTarget = m.keys[m.keyList.cursor]
			if msg.String() == "x" {
				if m.keyTarget.Status != "Inactive" {
					m.setDetailError(plainError("Deactivate this key and verify its replacement before deleting it."))
					return m, nil
				}
				m.keyAction = keyDelete
				m.mode = usersKeyDelete
				return m, m.confirmField.start()
			}
			// t toggles: an active key is deactivated, an inactive one activated.
			switch m.keyTarget.Status {
			case "Active":
				m.keyAction = keyDeactivate
			case "Inactive":
				m.keyAction = keyActivate
			default:
				return m, nil
			}
			m.mode = usersKeyReview
			return m, m.confirmField.start()
		}
		return m, nil
	}
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmCancelled:
		m.mode = usersKeys
		return m, nil
	case confirmOpen:
		return m, typed
	}
	ctx, id := m.mutation.start()
	client, username, action, keyID := m.client, m.detailUser, m.keyAction, m.keyTarget.AccessKeyID
	return m, func() tea.Msg {
		if action == keyCreate {
			key, err := client.RotateAccessKey(ctx, username)
			return usersResultMsg{id: id, kind: resultNewKey, username: username, key: key, err: err}
		}
		var err error
		if action == keyDelete {
			keys, listErr := client.ListAccessKeys(ctx, username)
			if listErr != nil {
				err = listErr
			} else {
				inactive := false
				for _, key := range keys {
					if key.AccessKeyID == keyID && key.Status == "Inactive" {
						inactive = true
					}
				}
				if !inactive {
					err = errors.New("This key is no longer inactive. Refresh and review before deleting.")
				} else {
					err = client.DeleteAccessKey(ctx, username, keyID)
				}
			}
		} else {
			err = client.SetAccessKeyActive(ctx, username, keyID, action == keyActivate)
		}
		return usersResultMsg{id: id, kind: resultKeyChange, username: username, message: fmt.Sprintf("Key %s: %s complete.", keyID, action), err: err}
	}
}
func (m usersModel) updateShowCreds(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.creds.editingPath {
		// Esc stops editing; a path the user changed asks first.
		if handled, discard := m.creds.discard.key(msg.String(), strings.TrimSpace(m.creds.pathInput.Value()) != m.creds.savePath); handled {
			if discard {
				m.creds.editingPath = false
				m.creds.pathInput.SetValue(m.creds.savePath)
			}
			return m, nil
		}
		switch msg.String() {
		case "enter":
			path := strings.TrimSpace(m.creds.pathInput.Value())
			if path == "" {
				m.creds.saveErr = plainError("Enter a destination path.")
				return m, nil
			}
			if err := saveCredentialsAt(path, m.creds.username, m.creds.accessKeyID, m.creds.secretKey); err != nil {
				m.creds.saveErr = err
				return m, nil
			}
			m.creds.saved = true
			m.creds.savePath = path
			m.creds.saveErr = nil
			m.creds.editingPath = false
			m.creds.message = "Credentials saved."
			return m, nil
		default:
			var cmd tea.Cmd
			m.creds.pathInput, cmd = m.creds.pathInput.Update(msg)
			return m, cmd
		}
	}
	if m.creds.confirmExit {
		switch msg.String() {
		case "esc", "n":
			m.creds.confirmExit = false
		case "a":
			m.creds.captured = true
			return m.closeCredentials()
		}
		return m, nil
	}
	switch msg.String() {
	case "v":
		m.creds.revealed = !m.creds.revealed
	case "c":
		writer := m.creds.copyText
		if writer == nil {
			writer = newCredentials("", "", "").copyText
		}
		data := fmt.Sprintf("AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s", m.creds.accessKeyID, m.creds.secretKey)
		if err := writer(data); err != nil {
			m.creds.saveErr = reword("Copy failed: "+errorLine(err), err)
			m.creds.message = "The secret remains available. Press c to retry."
		} else {
			m.creds.saveErr = nil
			m.creds.message = copiedSecretNote + " Save the credentials before leaving."
		}
	case "s":
		if m.creds.pathInput.Value() == "" {
			m.creds = newCredentials(m.creds.username, m.creds.accessKeyID, m.creds.secretKey)
		}
		m.creds.editingPath = true
		m.creds.pathInput.Focus()
		return m, textinput.Blink
	case "a":
		m.creds.captured = true
	case "esc", "q":
		// Never closes by accident: Esc says what closing means.
		m.creds.warned = true
	case "enter", "ctrl+c":
		if m.creds.saved || m.creds.captured {
			return m.closeCredentials()
		}
		m.creds.confirmExit = true
	}
	return m, nil
}
func (m usersModel) closeCredentials() (usersModel, tea.Cmd) {
	returnKeys := m.creds.returnKeys
	m.creds = credentialsModel{}
	if returnKeys {
		m.mode = usersKeys
		return m.loadKeys()
	}
	m.mode = usersList
	m.resetDetailState()
	return m.loadUsers()
}

// permissionLabel names a level in the users screens, where an admin
// chooses what to grant, so it says what the level lets the user do.
// levelLabel is the shorter name the top bar and Details tab use for the
// caller's own access.
func permissionLabel(p model.PermissionLevel) string {
	switch p {
	case "":
		return "None"
	case model.PermReadWrite:
		return "Read and upload"
	case model.PermReadWriteDelete:
		return "Read, upload, and delete"
	default:
		return "Read"
	}
}

// permissionLevels are the levels a permission picker offers, in key
// order: 1, 2 and 3.
var permissionLevels = []model.PermissionLevel{model.PermRead, model.PermReadWrite, model.PermReadWriteDelete}

// permissionHelp says what each level lets the user do.
var permissionHelp = map[model.PermissionLevel]string{
	model.PermRead:            "list and download files",
	model.PermReadWrite:       "also create or replace files",
	model.PermReadWriteDelete: "also remove files",
}

// permissionHints are a permission picker's keys.
var permissionHints = []keyHint{{"1/2/3", "choose"}, {"Esc", "back"}}

// permissionPicker is every permission choice: who and which bucket, the
// current level when one is being changed, then the three levels, the
// selected one highlighted. user and bucket are raw; current and selected
// may be "".
func permissionPicker(user, bucket string, current, selected model.PermissionLevel, inner int) []string {
	head := []kv{{"User", clean(user)}, {"Bucket", clean(bucket)}}
	if current != "" {
		head = append(head, kv{"Current", permissionLabel(current)})
	}
	lines := kvBlock(head, inner)
	choices, cursor := make([]string, len(permissionLevels)), -1
	for i, level := range permissionLevels {
		choices[i] = fmt.Sprintf("[%d] %s: %s", i+1, permissionLabel(level), permissionHelp[level])
		if level == selected {
			cursor = i
		}
	}
	return append(append(lines, "", "Choose the access:"), choiceLines(choices, cursor, inner)...)
}

// size is the area the users screens draw in, below the top bar.
func (m usersModel) size() (int, int) {
	return bodySize(m.width, m.height)
}

// listErr is the failure on the users list line, as shown (a rewording
// keeps its words), or nil.
func (m usersModel) listErr() error { return m.errs.get(errUserList, errUserAction) }

// messageStatus is the users list status line.
func (m usersModel) messageStatus() string {
	return m.statusLine(m.listErr(), m.message)
}

// detailStatus is the status line of a user's access and keys screens.
func (m usersModel) detailStatus() string {
	if m.customisedPolicy() {
		return "" // shown as the customised-policy notice above the list
	}
	return m.statusLine(m.detailErr(), m.detailMessage)
}

// statusLine is a users screen's status line: the running change, err
// (a denial is pinned as a notice instead), or message.
func (m usersModel) statusLine(err error, message string) string {
	width, _ := m.size()
	switch {
	case m.mutation.running:
		return warningStyle.Render(m.mutationStatus())
	case isDenial(err):
		return ""
	case err != nil:
		return errorStatus(err, m.detailsKey(), innerWidth(width))
	case message != "":
		return successStyle.Render(clean(message))
	}
	return ""
}

// dialogStatus is the lines under a users dialog's body, inner columns
// wide: the running change, err (errorLines), or message.
func (m usersModel) dialogStatus(err error, message string, inner int) []string {
	switch {
	case m.mutation.running:
		return []string{warningStyle.Render(m.mutationStatus())}
	case err != nil:
		return errorLines(err, "", inner, m.detailsKey())
	case message != "":
		return []string{successStyle.Render(clean(message))}
	}
	return nil
}

// customisedPolicy reports whether the user's s3m policy holds statements s3m
// did not write. s3m shows its own grants read-only and never rewrites it.
func (m usersModel) customisedPolicy() bool {
	return errors.Is(m.detailErr(), awsClient.ErrCustomisedPolicy)
}

// filterLine is the filter shown above a list, or "" when none is set.
func filterLine(f userFilter, count, total int) string {
	if f.query == "" && !f.active {
		return ""
	}
	return f.view(count, total)
}

func (m usersModel) view() string {
	width, height := m.size()
	if m.errView != nil {
		base := m
		base.errView = nil
		return m.errView.render(base.view(), width, height)
	}
	switch m.mode {
	case usersShowCreds:
		return m.viewCredentials()
	case usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview:
		base := m
		base.mode = usersList
		base.setMessage("")
		return m.newUserFrame().render(base.viewList(), width, height)
	case usersConfirmDelete, usersRefreshPolicies:
		base := m
		base.mode = usersList
		extra := ""
		if lines := m.dialogStatus(m.listErr(), m.message, popupInner(popupMedium, width)); lines != nil {
			extra = "\n\n" + strings.Join(lines, "\n")
		}
		return m.confirmSpec().render(m.confirmField, base.viewList(), width, height, popupMedium, m.dialogOffset, extra)
	case usersDetail:
		return m.viewDetail()
	case usersDetailPickBucket:
		return m.viewPickBucket()
	case usersDetailPickPerm:
		base := m
		base.mode = usersDetail
		if m.pendingAction == accessAdd {
			return m.addAccessFrame().render(base.viewDetail(), width, height)
		}
		return m.editPermissionFrame().render(base.viewDetail(), width, height)
	case usersDetailReview, usersDetailConfirmRemove:
		base := m
		base.mode = usersDetail
		f := m.confirmSpec().frame(m.confirmField, popupMedium, m.dialogOffset, m.detailExtra())
		if m.mutation.running {
			f.hints = cancelWaitHints
		}
		return f.render(base.viewDetail(), width, height)
	case usersKeys:
		return m.viewKeys()
	case usersKeyReview, usersKeyDelete:
		base := m
		base.mode = usersKeys
		return m.confirmSpec().render(m.confirmField, base.viewKeys(), width, height, popupMedium, m.dialogOffset, m.detailExtra())
	}
	return m.viewList()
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
	if len(m.items) > 0 || m.messageErr() == nil {
		// A refresh's notes go in its denial notice, else in a note box.
		p.notice = denialNotice(m.listErr(), clean(m.note), innerWidth(width), m.detailsKey())
	}
	p.note = noteBox(m.note, innerWidth(width))
	return p
}

// listHead is the lines above the users table: the filter, when set.
func (m usersModel) listHead() []string {
	if line := filterLine(m.filter, len(m.userIndices()), len(m.items)); line != "" {
		return []string{line}
	}
	return nil
}

func (m usersModel) viewList() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := m.listChrome(width)
	p.hints = filterHints(m.filter.active)
	if p.hints == nil {
		p.hints = screenHints(screenIDUsers, m.record, "", "", "enter", "c", "e", "a", "K", "x", "/", "R")
	}
	if m.loading {
		p.lines = []string{"Loading users..."}
		return p.render(width, height)
	}
	indices := m.userIndices()
	p.right = plural(len(m.items), "user")
	p.lines = m.listHead()
	if len(indices) == 0 {
		switch {
		case len(m.items) == 0 && isDenial(m.messageErr()):
			p.lines = append(p.lines, "")
			p.lines = append(p.lines, denialNotice(m.listErr(), "Managed users can't be shown.", inner, m.detailsKey())...)
			p.lines = append(p.lines, "", "  Press r to retry.")
		case len(m.items) == 0 && m.messageErr() != nil:
			p.lines = append(p.lines, "", "  User list is unavailable. Press r to retry.")
		case len(m.items) == 0:
			p.lines = append(p.lines, "", "  No managed users found. Press c to create one.")
		default:
			p.lines = append(p.lines, "", "  No users match this filter. Press / then Escape to clear.")
		}
		return p.render(width, height)
	}
	nameWidth := 16
	for _, i := range indices {
		nameWidth = max(nameWidth, ansi.StringWidth(m.items[i].label())+2)
	}
	nameWidth = max(10, min(nameWidth, inner-2-2-7-2-10))
	p.lines = append(p.lines, tableHeader("  "+pad("USERNAME", nameWidth)+"  "+pad("KEYS", 7)+"  CREATED", inner)...)
	start, end := m.list.window(len(indices), m.listRows())
	for row := start; row < end; row++ {
		u := m.items[indices[row]]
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

// accessRows is how many grants show on a user's bucket access: the
// panel's body less the lines above the table, the header and its rule.
func (m usersModel) accessRows() int {
	width, height := m.size()
	return max(1, m.detailChrome("Bucket access", width).bodyRows(height)-len(m.accessHead(innerWidth(width)))-2)
}

// keyRows is how many keys show: the panel's body less the column header
// and its rule.
func (m usersModel) keyRows() int {
	width, height := m.size()
	return max(1, m.detailChrome("Access keys", width).bodyRows(height)-2)
}

// detailChrome is a user's bucket access or keys panel without its body:
// its title, status and pinned notice.
func (m usersModel) detailChrome(title string, width int) panel {
	return panel{tabs: []string{title + " · " + clean(m.detailUser)}, keepLast: true, status: m.detailStatus(),
		notice: denialNotice(m.detailErr(), "", innerWidth(width), m.detailsKey()), note: noteBox(m.detailNote, innerWidth(width))}
}

// accessHead is the lines above a user's bucket access table: the
// customised-policy notice and the filter, when they show.
func (m usersModel) accessHead(inner int) []string {
	var head []string
	if m.customisedPolicy() {
		head = append(head, noticeLines("Customised policy", []string{
			"This user's s3m policy was changed outside s3m, so s3m won't edit it.",
			"Edit it in IAM. The grants s3m wrote are listed below.",
		}, inner-2, "")...)
		head = append(head, "")
	}
	if line := filterLine(m.detailFilter, len(m.accessIndices()), len(m.detailAccess)); line != "" {
		head = append(head, line)
	}
	return head
}

func (m usersModel) viewDetail() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := m.detailChrome("Bucket access", width)
	p.hints = filterHints(m.detailFilter.active)
	if p.hints == nil {
		p.hints = screenHints(screenIDUserAccess, m.record, "", "", "e", "a", "x", "K", "/", "esc")
	}
	if m.detailLoading {
		p.lines = []string{"Loading access..."}
		return p.render(width, height)
	}
	if !m.detailKnown && m.detailAccess == nil {
		p.lines = []string{"", "  Current bucket access is unavailable. Press r to retry."}
		p.hints = permitted([]gatedHint{{keyHint{"r", "retry"}, capNone}, hintFor(screenIDUserAccess, "K"), hintFor(screenIDUserAccess, "esc"), commandsHint}, m.record, "", "")
		return p.render(width, height)
	}
	if m.customisedPolicy() {
		p.hints = screenHints(screenIDUserAccess, m.record, "", "", "K", "/", "esc")
	}
	indices := m.accessIndices()
	p.right = plural(len(m.detailAccess), "bucket")
	p.lines = m.accessHead(inner)
	if len(indices) == 0 {
		p.lines = append(p.lines, "", "  No matching bucket access. Press a to add access.")
		return p.render(width, height)
	}
	nameWidth := 24
	for _, i := range indices {
		nameWidth = max(nameWidth, ansi.StringWidth(clean(m.detailAccess[i].Bucket))+2)
	}
	nameWidth = max(10, min(nameWidth, inner-2-2-26))
	p.lines = append(p.lines, tableHeader("  "+pad("BUCKET", nameWidth)+"  PERMISSION", inner)...)
	start, end := m.accessList.window(len(indices), m.accessRows())
	for row := start; row < end; row++ {
		a := m.detailAccess[indices[row]]
		cells := pad(middleTruncate(clean(a.Bucket), nameWidth), nameWidth) + "  " + permissionLabel(a.Permission)
		if row == m.accessList.cursor {
			p.lines = append(p.lines, cursorRow(cells, inner))
			continue
		}
		p.lines = append(p.lines, "  "+cells)
	}
	return p.render(width, height)
}

// newUserFrame is the New user wizard: one popup over the users list,
// four steps (name, bucket, permission, review) counted in its top border.
// Esc steps back; on step 1 it cancels, asking first if a name was typed.
func (m usersModel) newUserFrame() popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	f := popupFrame{title: "New user", steps: 4, size: popupMedium, keepLast: true, cursor: -1, offset: m.dialogOffset}
	notice := func() []string {
		if lines := m.dialogStatus(m.listErr(), m.message, inner); lines != nil {
			return append([]string{""}, lines...)
		}
		return nil
	}
	switch m.mode {
	case usersCreate:
		f.step = 1
		m.nameInput.Width = max(8, inner-4)
		f.lines = append([]string{"New username:", m.nameInput.View()}, notice()...)
		f.hints = []keyHint{{"Enter", "next"}, {"Esc", "cancel"}}
		if m.discard.asking {
			f.status = m.discard.status()
			f.hints = discardHints
		}
	case usersCreateBuckets:
		f.step = 2
		f.offset = 0
		f.lines = m.bucketPickerLines(true)
		f.hints = m.pickerHints()
	case usersCreatePerm:
		f.step = 3
		f.lines = permissionPicker(strings.TrimSpace(m.nameInput.Value()), m.pendingBucket, "", m.pendingPermission, inner)
		f.hints = permissionHints
	case usersCreateReview:
		f.step = 4
		f.lines = append(f.lines, "Review the new user:", "")
		f.lines = append(f.lines, kvBlock([]kv{{"Username", clean(m.nameInput.Value())}, {"Bucket", clean(m.pendingBucket)}, {"Access", permissionLabel(m.pendingPermission)}}, inner)...)
		f.lines = append(f.lines, "", dimStyle.Render("Creates the IAM user, its s3m policy and one access key."))
		f.hints = []keyHint{{"Enter", "create user"}, {"Esc", "back"}}
		if m.partialCreate {
			f.lines = append(f.lines, "", "Creation stopped after creating the user.", "Review the existing user in IAM.", "Do not repeat Create.")
			f.hints = []keyHint{{"Esc", "back"}}
		}
		if m.mutation.running {
			f.hints = cancelWaitHints
		}
		f.lines = append(f.lines, notice()...)
	}
	return f
}

// viewPickBucket draws Add bucket access over the user's access.
func (m usersModel) viewPickBucket() string {
	width, height := m.size()
	base := m
	base.mode = usersDetail
	return m.addAccessFrame().render(base.viewDetail(), width, height)
}

// pickerHead is the lines above the bucket list in a bucket picker popup:
// who it is for, any error, and the filter.
func (m usersModel) pickerHead(create bool, inner int) []string {
	who := "For " + clean(m.detailUser)
	if create {
		who = "Choose a bucket for " + clean(strings.TrimSpace(m.nameInput.Value()))
	}
	head := []string{dimStyle.Render(middleTruncate(who, inner))}
	if create {
		head = append(head, errorLines(m.listErr(), "", inner, m.detailsKey())...)
	}
	head = append(head, errorLines(m.errs.get(errUserPicker), "", inner, m.detailsKey())...)
	return append(head, m.pickerFilter.view(len(m.bucketIndices()), len(m.availableBuckets)))
}

// pickerRows is how many buckets show in a bucket picker popup.
func (m usersModel) pickerRows() int {
	width, height := m.size()
	create := m.mode == usersCreateBuckets
	return max(1, bodyRows(popupMedium, width, height, false)-len(m.pickerHead(create, popupInner(popupMedium, width)))-1)
}

// bucketPickerLines is a bucket picker's body: the head, then the buckets
// around the cursor and where the list is.
func (m usersModel) bucketPickerLines(create bool) []string {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	lines := m.pickerHead(create, inner)
	if m.loading || m.detailLoading {
		return append(lines, "Loading buckets...")
	}
	indices := m.bucketIndices()
	switch {
	case len(indices) == 0 && m.errs.get(errUserPicker) != nil && len(m.availableBuckets) == 0:
		return append(lines, viewBucketsUnavailable(m.errs.get(errUserPicker)))
	case len(indices) == 0:
		return append(lines, "No matching buckets. Clear the filter or create a bucket.")
	}
	nameWidth := max(10, inner-2-2-14)
	start, end := m.picker.window(len(indices), m.pickerRows())
	for row := start; row < end; row++ {
		b := m.availableBuckets[indices[row]]
		line := pad(middleTruncate(b.label(), nameWidth), nameWidth) + "  " + clean(b.region)
		if row == m.picker.cursor {
			lines = append(lines, cursorRow(line, inner))
			continue
		}
		lines = append(lines, "  "+line)
	}
	return append(lines, dimStyle.Render(fmt.Sprintf("Showing %d-%d of %d", start+1, end, len(indices))))
}

// pickerHints are a bucket picker's keys.
func (m usersModel) pickerHints() []keyHint {
	if hints := filterHints(m.pickerFilter.active); hints != nil {
		return hints
	}
	if m.loading || m.detailLoading {
		return []keyHint{{"r", "retry"}, {"Esc", "back"}}
	}
	return []keyHint{{"Enter", "select"}, {"/", "filter"}, {"r", "refresh"}, {"Esc", "back"}}
}

// addAccessFrame is Add bucket access: step 1 picks a bucket from a
// filtered list, step 2 chooses the permission, in the same popup.
func (m usersModel) addAccessFrame() popupFrame {
	f := popupFrame{title: "Add bucket access", step: 1, steps: 2, size: popupMedium, keepLast: true, cursor: -1}
	if m.mode == usersDetailPickPerm {
		f.step = 2
		width, _ := m.size()
		f.lines = permissionPicker(m.detailUser, m.pendingBucket, "", "", popupInner(popupMedium, width))
		f.hints = permissionHints
		return f
	}
	f.lines = m.bucketPickerLines(false)
	f.hints = m.pickerHints()
	return f
}

// editPermissionFrame changes a grant: the permission choice over the
// access list.
func (m usersModel) editPermissionFrame() popupFrame {
	width, _ := m.size()
	return popupFrame{title: "Change access", size: popupMedium, keepLast: true, cursor: -1, offset: m.dialogOffset,
		lines: permissionPicker(m.detailUser, m.pendingBucket, m.pendingOld, "", popupInner(popupMedium, width)), hints: permissionHints}
}

// detailExtra is the status or failure under a user's access or keys
// dialog.
func (m usersModel) detailExtra() string {
	width, _ := m.size()
	err := m.detailErr()
	if m.customisedPolicy() {
		err = nil // shown as the customised-policy notice on the screen
	}
	if lines := m.dialogStatus(err, m.detailMessage, popupInner(popupMedium, width)); lines != nil {
		return "\n\n" + strings.Join(lines, "\n")
	}
	return ""
}

// confirmSpec is the confirmation the current mode asks for.
func (m usersModel) confirmSpec() confirmSpec {
	switch m.mode {
	case usersConfirmDelete:
		return confirmSpec{tier: confirm.TypeName, title: "Delete user", action: "Delete user", want: m.deleteUser, lines: []string{
			warningStyle.Render("Delete user " + clean(m.deleteUser) + " and all their access keys?"),
			"Their policies are removed too. This cannot be undone."}}
	case usersRefreshPolicies:
		return confirmSpec{tier: confirm.TypeName, title: "Refresh s3m policies", action: "Refresh", want: "REFRESH", lines: []string{
			fmt.Sprintf("Re-apply current access for %s", plural(len(m.items), "managed user")),
			"(adds self-read). Each user's access stays the same."}}
	case usersDetailReview, usersDetailConfirmRemove:
		width, _ := m.size()
		rows := []kv{{"User", clean(m.detailUser)}, {"Bucket", clean(m.pendingBucket)}, {"Current", permissionLabel(m.pendingOld)}}
		if m.mode == usersDetailConfirmRemove || m.pendingAction == accessRemove {
			rows = append(rows, kv{"Requested", "Remove bucket access"})
			return confirmSpec{tier: confirm.TypeYes, title: "Remove access", action: "Remove access", lines: kvBlock(rows, popupInner(popupMedium, width))}
		}
		lines := kvBlock(append(rows, kv{"Requested", permissionLabel(m.pendingPermission)}), popupInner(popupMedium, width))
		if m.pendingAction == accessAdd {
			// A new grant is safe: a review is enough.
			return confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: lines}
		}
		return confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: lines}
	case usersKeyReview, usersKeyDelete:
		lines := strings.Split(m.keyDialogBody(), "\n")
		switch m.keyAction {
		case keyCreate:
			return confirmSpec{tier: confirm.Review, title: "Create access key", action: "Create key", lines: lines}
		case keyActivate:
			return confirmSpec{tier: confirm.Review, title: "Activate access key", action: "Activate key", lines: lines}
		case keyDeactivate:
			return confirmSpec{tier: confirm.TypeYes, title: "Deactivate access key", action: "Deactivate key", lines: lines}
		case keyDelete:
			return confirmSpec{tier: confirm.TypeName, title: "Delete access key", action: "Delete key", want: lastFour(m.keyTarget.AccessKeyID), lines: lines}
		}
	}
	return confirmSpec{tier: confirm.TypeYes, title: "Confirm", action: "Apply"}
}

func (m usersModel) keyDialogBody() string {
	var s string
	if m.keyAction == keyCreate {
		s = "Create new key. Existing keys remain active.\n\n1. Save or copy the new secret.\n2. Update dependent applications.\n3. Select the old key and explicitly deactivate it.\n4. Verify applications before deleting the old key."
	} else {
		s = fmt.Sprintf("Selected key: %s\nCurrent status: %s\nAction: %s", clean(m.keyTarget.AccessKeyID), clean(m.keyTarget.Status), m.keyAction)
		if m.currentSessionKeyID != "" && m.keyTarget.AccessKeyID == m.currentSessionKeyID {
			s += "\n" + warningStyle.Render("This key is used by the current session. Access may stop.")
		}
		if m.keyAction == keyDeactivate {
			s += "\nConfirm dependent applications use a replacement.\nYou can reactivate this key if needed."
		}
		if m.keyAction == keyDelete {
			s += "\nVerify the replacement works before deleting this key.\nDeletion cannot be reversed. To confirm, type the key ID's last 4 characters."
		}
	}
	return s
}

func (m usersModel) viewKeys() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := m.detailChrome("Access keys", width)
	p.hints = screenHints(screenIDUserKeys, m.record, "", "", "c", "t", "x", "r", "esc")
	if m.keyLoading {
		p.lines = []string{"Loading keys..."}
		return p.render(width, height)
	}
	if len(m.keys) == 0 {
		p.lines = []string{"", "  No keys found. Press c to create one."}
		return p.render(width, height)
	}
	p.right = plural(len(m.keys), "key")
	idWidth := max(12, min(24, inner-2-2-10-2-10))
	p.lines = tableHeader("  "+pad("KEY ID", idWidth)+"  "+pad("STATUS", 10)+"  CREATED", inner)
	start, end := m.keyList.window(len(m.keys), m.keyRows())
	for row := start; row < end; row++ {
		key := m.keys[row]
		id, status := clean(key.AccessKeyID), clean(key.Status)
		if status == "" {
			status = "Unknown"
		}
		state := dotUnknown
		switch status {
		case "Active":
			state = dotGood
		case "Inactive":
			state = dotInactive
		}
		created := key.CreateDate.Format("2006-01-02")
		if row == m.keyList.cursor {
			p.lines = append(p.lines, cursorRow(pad(id, idWidth)+"  "+pad(ansi.Strip(stateDot(state))+" "+status, 10)+"  "+created, inner))
			continue
		}
		p.lines = append(p.lines, "  "+pad(id, idWidth)+"  "+stateDot(state)+" "+pad(status, 8)+"  "+dimStyle.Render(created))
	}
	return p.render(width, height)
}

// viewCredentials draws the new key's credentials as a popup over the
// screen it was created from. It closes only with Enter: Esc shows why.
func (m usersModel) viewCredentials() string {
	width, height := m.size()
	base := m
	base.mode = usersList
	if m.creds.returnKeys {
		base.mode = usersKeys
	}
	base.creds = credentialsModel{}
	return m.credentialsFrame().render(base.view(), width, height)
}

// credentialsFrame is the credentials popup, amber while a secret shows.
func (m usersModel) credentialsFrame() popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	secret := "********************************"
	if m.creds.revealed {
		secret = m.creds.secretKey
	}
	// Values wrap under their label rather than being cut short: without a
	// working clipboard the user reads the secret by eye.
	lines := kvBlock([]kv{{"User", clean(m.creds.username)}, {"Access key ID", clean(m.creds.accessKeyID)}, {"Secret", secret}}, inner, kvWrap)
	// Wrap, then style each line, so a wrapped line keeps the style.
	lines = append(lines, "")
	for _, line := range wrap("Save this secret now. It cannot be retrieved later.", inner) {
		lines = append(lines, warningStyle.Render(line))
	}
	if m.creds.returnKeys {
		lines = append(lines, wrap("Existing keys remain active. Update applications first.", inner)...)
	}
	if m.creds.note != "" {
		lines = append(append(lines, ""), wrap(clean(m.creds.note), inner)...)
	}
	lines = append(lines, errorLines(m.creds.saveErr, "", inner, m.detailsKey())...)
	if m.creds.message != "" {
		for _, line := range wrap(clean(m.creds.message), inner) {
			lines = append(lines, successStyle.Render(line))
		}
	}
	if m.creds.saved {
		lines = append(lines, wrap("Saved: "+clean(m.creds.savePath), inner)...)
	}
	f := popupFrame{title: "New credentials", size: popupMedium, tone: popupWarn, keepLast: true, cursor: -1, offset: m.dialogOffset,
		hints: []keyHint{{"v", "reveal"}, {"c", "copy"}, {"s", "save"}, {"a", "captured"}, {"Enter", "done"}}}
	if m.creds.revealed {
		f.hints[0].label = "hide"
	}
	switch {
	case m.creds.confirmExit:
		lines = append(lines, "", warningStyle.Render(secretGoneWarning+" Leave without saving?"), "Confirm you captured the secret before leaving.")
		f.hints = []keyHint{{"a", "close, I saved it"}, {"Esc", "stay"}}
	case m.creds.editingPath:
		m.creds.pathInput.Width = max(8, inner-4)
		lines = append(lines, "", "Save to a new file (existing files stay unchanged):", m.creds.pathInput.View())
		f.hints = []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
		if m.creds.discard.asking {
			f.status = m.creds.discard.status()
			f.hints = discardHints
		}
	case !m.creds.saved:
		lines = append(lines, wrap("Save destination: "+clean(m.creds.savePath), inner)...)
	}
	if m.creds.warned && !m.creds.confirmExit && !m.creds.editingPath {
		f.status = warningStyle.Render(secretGoneWarning + " Press Enter to close.")
	}
	f.lines = lines
	return f
}
