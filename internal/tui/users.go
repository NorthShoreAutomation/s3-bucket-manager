package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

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

var nextUsersRequest atomic.Uint64

// usersResultMsg belongs to the users model even when another screen is visible.
// The request and username stop old reads from replacing a newer resource.
type usersResultMsg struct {
	id       uint64
	kind     string
	username string
	items    []userItem
	buckets  []bucketItem
	access   []model.BucketAccess
	keys     []model.AccessKey
	key      *model.AccessKey
	message  string
	count    int // users updated, for "refresh"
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
		return fmt.Sprintf("Filter: %s  (%d of %d)  esc: clear\n", clean(f.query), count, total)
	}
	return fmt.Sprintf("%d entries  /: filter\n", total)
}

type usersModel struct {
	// record is the session access record, shared with App.
	record                                                                 *sessionAccess
	client                                                                 *awsClient.Client
	items                                                                  []userItem
	cursor, offset                                                         int
	loading                                                                bool
	width, height                                                          int
	mode                                                                   usersMode
	nameInput                                                              textinput.Model
	confirmField                                                           confirmField // the typed text of the open confirmation
	message                                                                string
	messageError                                                           bool
	creds                                                                  credentialsModel
	detailUser                                                             string
	detailAccess                                                           []model.BucketAccess
	detailCursor, detailOffset                                             int
	detailLoading                                                          bool
	detailKnown                                                            bool
	detailMessage                                                          string
	detailError                                                            bool
	availableBuckets                                                       []bucketItem
	pickerCursor, pickerOffset                                             int
	pendingBucket                                                          string
	pendingPermission                                                      model.PermissionLevel
	pendingAccess                                                          []model.BucketAccess
	pendingAction                                                          string
	pendingOld                                                             model.PermissionLevel
	filter, pickerFilter, detailFilter                                     userFilter
	listRequest, detailRequest, pickerRequest, mutationRequest, keyRequest uint64
	mutating                                                               bool
	mutationCancel                                                         context.CancelFunc
	cancelRequested                                                        bool
	partialCreate                                                          bool
	deleteUser                                                             string
	keys                                                                   []model.AccessKey
	keyCursor, keyOffset                                                   int
	keyLoading                                                             bool
	keyListKnown                                                           bool
	keyTarget                                                              model.AccessKey
	keyAction                                                              string
	currentSessionKeyID                                                    string
	dialogOffset                                                           int
	// Raw failures behind message, detailMessage and the bucket picker, for
	// the details view. Each is nil when its line is not an error.
	messageErr, detailErr, pickerErr error
	inspectText                      string
	errView                          *errorDetailsView // the open error details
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
	m.detailCursor = 0
	m.detailOffset = 0
	m.detailLoading = false
	m.detailKnown = false
	m.detailMessage = ""
	m.detailErr = nil
	m.detailError = false
	m.pendingBucket = ""
	m.pendingAccess = nil
	m.detailFilter = userFilter{}
}
func (m usersModel) ownsInput() bool {
	return m.inspectText != "" || m.mutating || m.filter.active || m.pickerFilter.active || m.detailFilter.active || (m.mode != usersList && m.mode != usersDetail)
}

// setMessageError shows err on the users message line, after prefix.
func (m *usersModel) setMessageError(prefix string, err error) {
	m.message = prefix + errorLine(err)
	m.messageError = true
	m.messageErr = err
}

// setDetailError shows err on the detail message line.
func (m *usersModel) setDetailError(err error) {
	m.detailMessage = errorLine(err)
	m.detailError = true
	m.detailErr = err
}

// visibleError is the failure behind the error line the current screen shows.
func (m usersModel) visibleError() error {
	switch m.mode {
	case usersShowCreds:
		return m.creds.saveErr
	case usersCreateBuckets, usersDetailPickBucket:
		if m.pickerErr != nil {
			return m.pickerErr
		}
		if m.mode == usersCreateBuckets && m.messageError {
			return m.messageErr
		}
		return nil
	case usersList, usersCreate, usersCreatePerm, usersCreateReview, usersConfirmDelete, usersRefreshPolicies:
		if m.messageError {
			return m.messageErr
		}
	case usersDetail, usersDetailReview, usersDetailConfirmRemove, usersKeys, usersKeyReview, usersKeyDelete:
		if m.detailError {
			return m.detailErr
		}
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

// errorNotice renders a message line, with the details key when err is set.
func (m usersModel) errorNotice(text string, isError bool, err error) string {
	text = clean(text)
	if text == "" || !isError || err == nil {
		return m.notice(text, isError)
	}
	return errorStyle.Render(text) + detailsHint(m.detailsKey()) + "\n"
}

func (m *usersModel) init() tea.Cmd {
	m.loading = true
	m.listRequest = nextUsersRequest.Add(1)
	id, client := m.listRequest, m.client
	return func() tea.Msg {
		users, err := client.ListManagedUsers(context.Background())
		items := make([]userItem, len(users))
		for i, u := range users {
			items[i] = userItem{name: u.Name, keyCount: u.KeyCount, keyCountKnown: u.KeyCountKnown, created: u.CreateDate.Format("2006-01-02")}
		}
		return usersResultMsg{id: id, kind: "list", items: items, err: err}
	}
}
func (m usersModel) loadUsers() (usersModel, tea.Cmd) { cmd := m.init(); return m, cmd }
func (m usersModel) loadAccess() (usersModel, tea.Cmd) {
	m.detailLoading = true
	m.detailRequest = nextUsersRequest.Add(1)
	id, username, client := m.detailRequest, m.detailUser, m.client
	return m, func() tea.Msg {
		access, err := client.GetUserBucketAccess(context.Background(), username)
		return usersResultMsg{id: id, kind: "access", username: username, access: access, err: err}
	}
}
func (m usersModel) loadKeys() (usersModel, tea.Cmd) {
	m.keyLoading = true
	m.keyRequest = nextUsersRequest.Add(1)
	id, username, client := m.keyRequest, m.detailUser, m.client
	return m, func() tea.Msg {
		keys, err := client.ListAccessKeys(context.Background(), username)
		return usersResultMsg{id: id, kind: "keys", username: username, keys: keys, err: err}
	}
}
func (m usersModel) loadBucketPicker() (usersModel, tea.Cmd) {
	m.pickerRequest = nextUsersRequest.Add(1)
	m.loading = true
	m.pickerCursor = 0
	m.pickerOffset = 0
	m.pickerFilter = userFilter{}
	id, username, client := m.pickerRequest, m.detailUser, m.client
	return m, func() tea.Msg {
		buckets, err := client.ListBuckets(context.Background())
		items := make([]bucketItem, len(buckets))
		for i, b := range buckets {
			items[i] = bucketItem{name: b.Name, region: b.Region}
		}
		return usersResultMsg{id: id, kind: "buckets", username: username, buckets: items, err: err}
	}
}

func (m *usersModel) beginMutation() context.Context {
	m.mutating = true
	m.cancelRequested = false
	m.mutationRequest = nextUsersRequest.Add(1)
	ctx, cancel := context.WithCancel(context.Background())
	m.mutationCancel = cancel
	return ctx
}

func (m *usersModel) finishMutation() {
	if m.mutationCancel != nil {
		m.mutationCancel()
		m.mutationCancel = nil
	}
	m.mutating = false
	m.cancelRequested = false
}

func (m usersModel) mutationStatus() string {
	if m.cancelRequested {
		return "Cancelling. Waiting for the service result."
	}
	return "Applying. Esc / Ctrl+C: Cancel and wait."
}
func (m usersModel) update(msg tea.Msg) (usersModel, tea.Cmd) {
	previousMode := m.mode
	if key, ok := msg.(tea.KeyMsg); ok && m.inspectText == "" && !isDetailsKey(key.String(), m.detailsKey()) {
		// An action's denial notice clears on the next key; a denied list
		// stays explained in place of the list.
		if m.mode == usersList && m.messageError && isDenial(m.messageErr) && len(m.items) > 0 {
			m.message, m.messageError, m.messageErr = "", false, nil
		}
		if (m.mode == usersDetail && m.detailKnown || m.mode == usersKeys && m.keyListKnown) && m.detailError && isDenial(m.detailErr) {
			m.detailMessage, m.detailError, m.detailErr = "", false, nil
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
	case errMsg:
		m.loading = false
		m.detailLoading = false
		m.keyLoading = false
		m.finishMutation()
		m.setMessageError("", msg.err)
	case usersLoadedMsg:
		m.replaceUsers(msg.users)
		m.loading = false
	case credentialsMsg:
		m.creds = newCredentials(msg.username, msg.accessKeyID, msg.secretKey)
		m.mode = usersShowCreds
		m.loading = false
		m.finishMutation()
	case userAccessLoadedMsg:
		if msg.username == m.detailUser && m.mode != usersList && m.mode != usersCreateBuckets {
			m.detailAccess = append([]model.BucketAccess(nil), msg.access...)
			m.detailLoading = false
			m.detailKnown = true
			m.clampDetail()
		}
	case accessUpdatedMsg:
		if msg.username == m.detailUser && m.mode != usersList {
			m.detailAccess = append([]model.BucketAccess(nil), msg.access...)
			m.detailKnown = true
			m.detailLoading = false
			m.finishMutation()
			m.detailMessage = msg.message
			m.detailErr = nil
			m.detailError = false
			m.clampDetail()
		}
	case createBucketPickerLoadedMsg:
		if m.mode == usersCreateBuckets {
			m.availableBuckets = append([]bucketItem(nil), msg.items...)
			m.loading = false
			m.pickerCursor = 0
		}
	case detailBucketPickerLoadedMsg:
		if msg.username == m.detailUser && m.mode == usersDetailPickBucket {
			m.setAvailableBuckets(msg.items)
			m.loading = false
			m.detailLoading = false
			m.pickerCursor = 0
		}
	case operationDoneMsg:
		m.message = msg.message
		m.messageErr = nil
		m.mode = usersList
		return m.loadUsers()
	case tea.KeyMsg:
		if m.errView != nil {
			if m.errView.update(msg) {
				m.errView, m.inspectText = nil, ""
			}
			return m, nil
		}
		if m.mutating {
			if msg.String() == "esc" || msg.String() == "ctrl+c" {
				m.cancelRequested = true
				if m.mutationCancel != nil {
					m.mutationCancel()
				}
			}
			return m, nil
		}
		if err := m.visibleError(); err != nil && isDetailsKey(msg.String(), m.detailsKey()) {
			m.inspectText = errorDetails(err)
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
	wasCancelled := m.cancelRequested
	if wasCancelled && errors.Is(r.err, context.Canceled) {
		var partial *awsClient.PartialUserCreationError
		if !errors.As(r.err, &partial) {
			r.err = &annotatedError{prefix: "Cancellation requested. The service may have completed the request. Refresh before retrying: ", err: r.err}
		}
	}
	switch r.kind {
	case "list":
		if r.id != m.listRequest {
			return m, nil
		}
		m.loading = false
		m.replaceUsers(r.items)
		if r.err != nil {
			m.setMessageError("Partial user list: ", r.err)
			if len(r.items) == 0 {
				m.setMessageError("Could not load users: ", r.err)
			}
		} else {
			m.messageError = false
			if m.message == "" || strings.HasPrefix(m.message, "Partial user list:") || strings.HasPrefix(m.message, "Could not load users:") {
				m.message = ""
				m.messageErr = nil
			}
		}
	case "access":
		if r.id != m.detailRequest || r.username != m.detailUser {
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
			m.detailError = false
			m.detailMessage = ""
			m.detailErr = nil
			m.clampDetail()
			if assign {
				m.mode = usersDetailPickBucket
				m.pendingAction = "add"
				return m.loadBucketPicker()
			}
		}
	case "buckets":
		if r.id != m.pickerRequest || (m.mode != usersCreateBuckets && m.mode != usersDetailPickBucket) || r.username != m.detailUser {
			return m, nil
		}
		m.loading = false
		m.pickerErr = r.err
		if r.err != nil {
			m.availableBuckets = nil
		} else {
			m.setAvailableBuckets(r.buckets)
			// Back in the wizard, the bucket chosen before stays chosen.
			if m.mode == usersCreateBuckets && m.pendingBucket != "" {
				for i, idx := range m.bucketIndices() {
					if m.availableBuckets[idx].name == m.pendingBucket {
						m.pickerCursor = i
					}
				}
			}
		}
	case "permission":
		if r.id != m.mutationRequest || r.username != m.detailUser {
			return m, nil
		}
		m.finishMutation()
		m.detailLoading = false
		if r.err != nil {
			m.setDetailError(r.err)
			return m, nil
		}
		m.detailAccess = append([]model.BucketAccess(nil), r.access...)
		m.detailKnown = true
		m.detailMessage = r.message
		m.detailErr = nil
		m.detailError = false
		m.pendingAccess = nil
		m.mode = usersDetail
		m.clampDetail()
		return m.loadAccess()
	case "create", "new-key":
		if r.id != m.mutationRequest {
			return m, nil
		}
		m.finishMutation()
		m.loading = false
		m.keyLoading = false
		if r.err != nil && r.key == nil {
			m.setMessageError("", r.err)
			if r.kind == "new-key" {
				m.setDetailError(r.err)
			}
			var partial *awsClient.PartialUserCreationError
			m.partialCreate = errors.As(r.err, &partial)
			return m, nil
		}
		if r.key != nil {
			m.creds = newCredentials(r.username, r.key.AccessKeyID, r.key.SecretAccessKey)
			m.creds.returnKeys = r.kind == "new-key"
			m.mode = usersShowCreds
			m.message = ""
			m.messageErr = nil
			m.messageError = false
			if wasCancelled {
				m.creds.message = "Key creation completed before cancellation. Save this secret."
			}
			if r.err != nil {
				m.creds.saveError = errorLine(r.err)
				m.creds.saveErr = r.err
			}
		}
	case "keys":
		if r.id != m.keyRequest || r.username != m.detailUser {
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
			m.detailMessage = ""
			m.detailErr = nil
			m.detailError = false
			m.keyCursor = max(0, min(m.keyCursor, len(m.keys)-1))
		}
	case "key-change":
		if r.id != m.mutationRequest || r.username != m.detailUser {
			return m, nil
		}
		m.finishMutation()
		if r.err != nil {
			m.setDetailError(r.err)
			return m, nil
		}
		m.mode = usersKeys
		m.detailMessage = r.message
		m.detailErr = nil
		m.detailError = false
		return m.loadKeys()
	case "refresh":
		if r.id != m.mutationRequest {
			return m, nil
		}
		m.finishMutation()
		m.mode = usersList
		if r.err != nil {
			m.setMessageError(fmt.Sprintf("Refreshed %s, then stopped: ", plural(r.count, "user")), r.err)
			return m, nil
		}
		m.message = r.message
		m.messageErr = nil
		m.messageError = false
		return m, nil
	case "delete":
		if r.id != m.mutationRequest {
			return m, nil
		}
		m.finishMutation()
		if r.err != nil {
			m.setMessageError("", r.err)
			return m, nil
		}
		m.message = r.message
		m.messageErr = nil
		m.messageError = false
		m.mode = usersList
		return m.loadUsers()
	}
	return m, nil
}
func (m *usersModel) replaceUsers(items []userItem) {
	focused := ""
	indices := m.userIndices()
	if m.cursor >= 0 && m.cursor < len(indices) {
		focused = m.items[indices[m.cursor]].name
	}
	m.items = append([]userItem(nil), items...)
	indices = m.userIndices()
	m.cursor = max(0, min(m.cursor, len(indices)-1))
	for i, index := range indices {
		if m.items[index].name == focused {
			m.cursor = i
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
	m.detailCursor = max(0, min(m.detailCursor, len(m.accessIndices())-1))
}

// userMove moves a users-screen cursor with listMove: arrows and j/k wrap,
// PgUp/PgDn clamp, Home/End jump.
func userMove(cursor *int, key string, count, rows int) {
	if next, ok := listMove(key, *cursor, count, rows, true); ok {
		*cursor = next
	}
	*cursor = max(0, min(*cursor, count-1))
}
func (m usersModel) updateList(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.filter.key(msg) {
		m.cursor = 0
		m.offset = 0
		return m, nil
	}
	indices := m.userIndices()
	userMove(&m.cursor, msg.String(), len(indices), m.rows())
	switch msg.String() {
	case "esc":
		if m.filter.query != "" {
			m.filter.query = ""
			m.cursor = 0
			m.offset = 0
		}
	case "c":
		m.resetDetailState()
		m.pendingPermission = ""
		m.discard = discardPrompt{}
		m.mode = usersCreate
		m.nameInput.SetValue("")
		m.nameInput.Focus()
		m.partialCreate = false
		m.message = ""
		m.messageErr = nil
		return m, textinput.Blink
	case "r":
		return m.loadUsers()
	case "x":
		if len(indices) > 0 {
			m.deleteUser = m.items[indices[m.cursor]].name
			m.mode = usersConfirmDelete
			return m, m.confirmField.start()
		}
	case "R":
		if !m.loading {
			m.mode = usersRefreshPolicies
			m.message, m.messageErr, m.messageError = "", nil, false
			return m, m.confirmField.start()
		}
	case "enter", "right", "l", "e", "a":
		if len(indices) > 0 {
			// a opens the add-bucket picker once the user's current access
			// has loaded, so the new grant never replaces unread access.
			m.assignAfterLoad = msg.String() == "a"
			m.detailUser = m.items[indices[m.cursor]].name
			m.detailCursor = 0
			m.detailOffset = 0
			m.detailFilter = userFilter{}
			m.mode = usersDetail
			m.detailAccess = nil
			m.detailKnown = false
			return m.loadAccess()
		}
	case "K":
		if len(indices) > 0 {
			m.detailUser = m.items[indices[m.cursor]].name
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
			m.message, m.messageErr, m.messageError = "", nil, false
		}
		return m, nil
	}
	switch msg.String() {
	case "enter":
		name := strings.TrimSpace(m.nameInput.Value())
		if name == "" {
			m.message = "Enter a username."
			m.messageErr = nil
			m.messageError = true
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
		m.pickerCursor = 0
		m.pickerOffset = 0
		return m, nil
	}
	indices := m.bucketIndices()
	userMove(&m.pickerCursor, msg.String(), len(indices), m.pickerRows())
	switch msg.String() {
	case "enter":
		if !m.loading && len(indices) > 0 {
			m.pendingBucket = m.availableBuckets[indices[m.pickerCursor]].name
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
		ctx := m.beginMutation()
		id, client, username, bucket, permission := m.mutationRequest, m.client, strings.TrimSpace(m.nameInput.Value()), m.pendingBucket, m.pendingPermission
		return m, func() tea.Msg {
			key, err := client.CreateManagedUser(ctx, username, []model.BucketAccess{{Bucket: bucket, Permission: permission}})
			return usersResultMsg{id: id, kind: "create", username: username, key: key, err: err}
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
	ctx := m.beginMutation()
	id, client := m.mutationRequest, m.client
	return m, func() tea.Msg {
		res, err := client.RefreshManagedPolicies(ctx)
		msg := fmt.Sprintf("Refreshed s3m policies for %s.", plural(res.Updated, "managed user"))
		if n := len(res.Customised); n > 0 {
			msg += fmt.Sprintf(" Skipped %s with customised policies (edit in IAM).", plural(n, "user"))
		}
		return usersResultMsg{id: id, kind: "refresh", count: res.Updated, message: msg, err: err}
	}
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
	ctx := m.beginMutation()
	id, client, username := m.mutationRequest, m.client, m.deleteUser
	return m, func() tea.Msg {
		err := client.DeleteManagedUser(ctx, username)
		return usersResultMsg{id: id, kind: "delete", username: username, message: fmt.Sprintf("Deleted user %q", username), err: err}
	}
}
func (m usersModel) updateDetail(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.detailFilter.key(msg) {
		m.detailCursor = 0
		m.detailOffset = 0
		return m, nil
	}
	indices := m.accessIndices()
	userMove(&m.detailCursor, msg.String(), len(indices), m.rows())
	if m.customisedPolicy() {
		switch msg.String() {
		case "enter", "e", "a", "x":
			return m, nil // the notice says why; s3m never rewrites this policy
		}
	}
	switch msg.String() {
	case "enter", "e":
		if !m.detailLoading && len(indices) > 0 {
			a := m.detailAccess[indices[m.detailCursor]]
			m.pendingBucket = a.Bucket
			m.pendingOld = a.Permission
			m.pendingPermission = a.Permission
			m.pendingAction = "edit"
			m.mode = usersDetailPickPerm
		}
	case "a":
		if !m.detailLoading && (m.detailKnown || m.detailAccess != nil) {
			m.mode = usersDetailPickBucket
			m.pendingAction = "add"
			return m.loadBucketPicker()
		}
	case "x":
		if !m.detailLoading && len(indices) > 0 {
			a := m.detailAccess[indices[m.detailCursor]]
			m.pendingBucket = a.Bucket
			m.pendingOld = a.Permission
			m.pendingAction = "remove"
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
		m.pickerCursor = 0
		m.pickerOffset = 0
		return m, nil
	}
	indices := m.bucketIndices()
	userMove(&m.pickerCursor, msg.String(), len(indices), m.pickerRows())
	switch msg.String() {
	case "enter":
		if !m.loading && len(indices) > 0 {
			m.pendingBucket = m.availableBuckets[indices[m.pickerCursor]].name
			m.pendingOld = ""
			m.pendingAction = "add"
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
		if m.pendingAction == "add" {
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
		ctx := m.beginMutation()
		id, client, username, access := m.mutationRequest, m.client, m.detailUser, append([]model.BucketAccess(nil), m.pendingAccess...)
		return m, func() tea.Msg {
			err := client.SetUserBucketAccess(ctx, username, access)
			return usersResultMsg{id: id, kind: "permission", username: username, access: access, message: "Permissions updated.", err: err}
		}
	}
	return m, nil
}

func (m usersModel) updateKeys(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if m.mode == usersKeys {
		userMove(&m.keyCursor, msg.String(), len(m.keys), m.rows())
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
				m.detailMessage = "Key count is unknown. Refresh the key list before creating a key."
				m.detailErr = nil
				m.detailError = true
				return m, nil
			}
			if len(m.keys) >= 2 {
				m.detailMessage = "Two keys already exist. Deactivate and delete an unused key before creating another."
				m.detailErr = nil
				m.detailError = true
				return m, nil
			}
			m.keyAction = "create"
			m.mode = usersKeyReview
			return m, m.confirmField.start()
		case "x", "t":
			if m.keyLoading || len(m.keys) == 0 {
				return m, nil
			}
			m.keyTarget = m.keys[m.keyCursor]
			if msg.String() == "x" {
				if m.keyTarget.Status != "Inactive" {
					m.detailMessage = "Deactivate this key and verify its replacement before deleting it."
					m.detailErr = nil
					m.detailError = true
					return m, nil
				}
				m.keyAction = "delete"
				m.mode = usersKeyDelete
				return m, m.confirmField.start()
			}
			// t toggles: an active key is deactivated, an inactive one activated.
			switch m.keyTarget.Status {
			case "Active":
				m.keyAction = "deactivate"
			case "Inactive":
				m.keyAction = "activate"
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
	ctx := m.beginMutation()
	id, client, username, action, keyID := m.mutationRequest, m.client, m.detailUser, m.keyAction, m.keyTarget.AccessKeyID
	return m, func() tea.Msg {
		if action == "create" {
			key, err := client.RotateAccessKey(ctx, username)
			return usersResultMsg{id: id, kind: "new-key", username: username, key: key, err: err}
		}
		var err error
		if action == "delete" {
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
			err = client.SetAccessKeyActive(ctx, username, keyID, action == "activate")
		}
		return usersResultMsg{id: id, kind: "key-change", username: username, message: fmt.Sprintf("Key %s: %s complete.", keyID, action), err: err}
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
				m.creds.saveError = "Enter a destination path."
				m.creds.saveErr = nil
				return m, nil
			}
			if err := saveCredentialsAt(path, m.creds.username, m.creds.accessKeyID, m.creds.secretKey); err != nil {
				m.creds.saveError = errorLine(err)
				m.creds.saveErr = err
				return m, nil
			}
			m.creds.saved = true
			m.creds.savePath = path
			m.creds.saveError = ""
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
			m.creds.saveError = "Copy failed: " + errorLine(err)
			m.creds.saveErr = err
			m.creds.message = "The secret remains available. Press c to retry."
		} else {
			m.creds.saveError = ""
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
func permissionChoices() string {
	return "[1] Read: list and download files\n[2] Read and upload: also create or replace files\n[3] Read, upload, and delete: also remove files\n"
}
func userBounds(cursor, offset, count, rows int) (int, int) {
	if count == 0 {
		return 0, 0
	}
	cursor = max(0, min(cursor, count-1))
	offset = max(0, min(offset, max(0, count-rows)))
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+rows {
		offset = cursor - rows + 1
	}
	return offset, min(count, offset+rows)
}
func (m usersModel) notice(text string, isError bool) string {
	text = clean(text)
	if text == "" {
		return ""
	}
	if isError {
		return errorStyle.Render(text) + "\n"
	}
	return successStyle.Render(text) + "\n"
}

// size is the area the users screens draw in, below the top bar.
func (m usersModel) size() (int, int) {
	width, height := m.width, m.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 23
	}
	return width, height
}

// messageStatus is the users list status line.
func (m usersModel) messageStatus() string {
	if m.mutating {
		return warningStyle.Render(m.mutationStatus())
	}
	if m.messageError && isDenial(m.messageErr) {
		return "" // shown as a permission notice (userNotice)
	}
	return strings.TrimSuffix(m.errorNotice(m.message, m.messageError, m.messageErr), "\n")
}

// userNotice is the permission notice for a denied users-screen action,
// pinned above the bottom border, or inside a dialog of width dw.
func (m usersModel) userNotice(err error, isError bool, dw int) []string {
	if !isError || !isDenial(err) {
		return nil
	}
	return noticeLinesHint(noticeTitle, denialLines(err, ""), innerWidth(dw), m.detailsKey())
}

// detailStatus is the status line of a user's access and keys screens.
func (m usersModel) detailStatus() string {
	if m.mutating {
		return warningStyle.Render(m.mutationStatus())
	}
	if m.detailError && isDenial(m.detailErr) {
		return "" // shown as a permission notice (userNotice)
	}
	if m.customisedPolicy() {
		return "" // shown as the customised-policy notice above the list
	}
	return strings.TrimSuffix(m.errorNotice(m.detailMessage, m.detailError, m.detailErr), "\n")
}

// customisedPolicy reports whether the user's s3m policy holds statements s3m
// did not write. s3m shows its own grants read-only and never rewrites it.
func (m usersModel) customisedPolicy() bool {
	return m.detailErr != nil && errors.Is(m.detailErr, awsClient.ErrCustomisedPolicy)
}

// filterLine is the filter shown above a list, or "" when none is set.
func filterLine(f userFilter, count, total int) string {
	if f.query == "" && !f.active {
		return ""
	}
	return strings.TrimSuffix(f.view(count, total), "\n")
}

func filterHints(f userFilter) []keyHint {
	if f.active {
		return []keyHint{{"Enter", "keep results"}, {"Esc", "clear filter"}}
	}
	return nil
}

func (m usersModel) view() string {
	width, height := m.size()
	if m.errView != nil {
		base := m
		base.errView, base.inspectText = nil, ""
		return m.errView.render(base.view(), width, height)
	}
	switch m.mode {
	case usersShowCreds:
		return m.viewCredentials()
	case usersCreate, usersCreateBuckets, usersCreatePerm, usersCreateReview:
		base := m
		base.mode = usersList
		base.message, base.messageErr, base.messageError = "", nil, false
		return m.newUserFrame().render(base.viewList(), width, height)
	case usersConfirmDelete, usersRefreshPolicies:
		base := m
		base.mode = usersList
		extra := ""
		if m.mutating {
			extra += "\n\n" + m.mutationStatus()
		} else if status := m.messageStatus(); status != "" {
			extra += "\n\n" + status
		}
		extra += m.userDialogNotice(m.messageErr, m.messageError)
		return m.confirmSpec().render(m.confirmField, base.viewList(), width, height, 64, m.dialogOffset, extra)
	case usersDetail:
		return m.viewDetail()
	case usersDetailPickBucket:
		return m.viewPickBucket()
	case usersDetailPickPerm:
		base := m
		base.mode = usersDetail
		if m.pendingAction == "add" {
			return m.addAccessFrame().render(base.viewDetail(), width, height)
		}
		title, body, footer := m.detailDialog()
		return renderDialog(base.viewDetail(), panel{tabs: []string{title}, footer: footer}, body, width, height, 64, m.dialogOffset)
	case usersDetailReview, usersDetailConfirmRemove:
		base := m
		base.mode = usersDetail
		spec := m.confirmSpec()
		p := panel{tabs: []string{spec.title}, footer: spec.footer()}
		if m.mutating {
			p.footer = "Esc / Ctrl+C: Cancel and wait"
		}
		return renderDialog(base.viewDetail(), p, spec.body(m.confirmField)+m.detailExtra(), width, height, 64, m.dialogOffset)
	case usersKeys:
		return m.viewKeys()
	case usersKeyReview, usersKeyDelete:
		base := m
		base.mode = usersKeys
		return m.confirmSpec().render(m.confirmField, base.viewKeys(), width, height, 68, m.dialogOffset, m.detailExtra())
	}
	return m.viewList()
}

// rows is how many list rows fit: borders, filter, column header and status.
func (m usersModel) rows() int {
	_, height := m.size()
	return max(1, height-6) // borders, title rows, header and its rule
}

func (m usersModel) viewList() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := panel{tabs: []string{"Managed users"}, keepLast: true, status: m.messageStatus()}
	if len(m.items) > 0 || !m.messageError {
		p.notice = m.userNotice(m.messageErr, m.messageError, width)
	}
	p.hints = filterHints(m.filter)
	if p.hints == nil {
		p.hints = []keyHint{{"Enter", "open"}, {"c", "create"}, {"e", "permission"}, {"a", "assign"}, {"K", "keys"}, {"x", "delete"}, {"/", "filter"}, {"R", "refresh policies"}, {"?", "commands"}}
		p.hints = permittedHints(p.hints, screenIDUsers, m.record, "", "")
	}
	if m.loading {
		p.lines = []string{"Loading users..."}
		return p.render(width, height)
	}
	indices := m.userIndices()
	p.right = plural(len(m.items), "user")
	if line := filterLine(m.filter, len(indices), len(m.items)); line != "" {
		p.lines = append(p.lines, line)
	}
	if len(indices) == 0 {
		switch {
		case len(m.items) == 0 && m.messageError && isDenial(m.messageErr):
			p.lines = append(p.lines, "")
			p.lines = append(p.lines, noticeLinesHint(noticeTitle, denialLines(m.messageErr, "Managed users can't be shown."), inner, m.detailsKey())...)
			p.lines = append(p.lines, "", "  Press r to retry.")
		case len(m.items) == 0 && m.messageError:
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
	start, end := userBounds(m.cursor, m.offset, len(indices), m.rows())
	for row := start; row < end; row++ {
		u := m.items[indices[row]]
		count := "Unknown"
		if u.keyCountKnown {
			count = fmt.Sprint(u.keyCount)
		}
		cells := pad(middleTruncate(u.label(), nameWidth), nameWidth) + "  " + pad(count, 7) + "  "
		if row == m.cursor {
			p.lines = append(p.lines, rowSelectedStyle.Render(pad("▸ "+cells+u.created, inner)))
			continue
		}
		p.lines = append(p.lines, "  "+cells+dimStyle.Render(u.created))
	}
	return p.render(width, height)
}

func (m usersModel) viewDetail() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := panel{tabs: []string{"Bucket access · " + clean(m.detailUser)}, keepLast: true, status: m.detailStatus(), notice: m.userNotice(m.detailErr, m.detailError, width)}
	p.hints = filterHints(m.detailFilter)
	if p.hints == nil {
		p.hints = []keyHint{{"e", "edit"}, {"a", "add"}, {"x", "remove"}, {"K", "keys"}, {"/", "filter"}, {"Esc", "back"}, {"?", "commands"}}
		p.hints = permittedHints(p.hints, screenIDUserAccess, m.record, "", "")
	}
	if m.detailLoading {
		p.lines = []string{"Loading access..."}
		return p.render(width, height)
	}
	if !m.detailKnown && m.detailAccess == nil {
		p.lines = []string{"", "  Current bucket access is unavailable. Press r to retry."}
		p.hints = permittedHints([]keyHint{{"r", "retry"}, {"K", "keys"}, {"Esc", "back"}, {"?", "commands"}}, screenIDUserAccess, m.record, "", "")
		return p.render(width, height)
	}
	if m.customisedPolicy() {
		p.hints = []keyHint{{"K", "keys"}, {"/", "filter"}, {"Esc", "back"}, {"?", "commands"}}
		p.lines = append(p.lines, noticeLines("Customised policy", []string{
			"This user's s3m policy was changed outside s3m, so s3m won't edit it.",
			"Edit it in IAM. The grants s3m wrote are listed below.",
		}, inner-2)...)
		p.lines = append(p.lines, "")
	}
	indices := m.accessIndices()
	p.right = plural(len(m.detailAccess), "bucket")
	if line := filterLine(m.detailFilter, len(indices), len(m.detailAccess)); line != "" {
		p.lines = append(p.lines, line)
	}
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
	start, end := userBounds(m.detailCursor, m.detailOffset, len(indices), m.rows())
	for row := start; row < end; row++ {
		a := m.detailAccess[indices[row]]
		cells := pad(middleTruncate(clean(a.Bucket), nameWidth), nameWidth) + "  " + permissionLabel(a.Permission)
		if row == m.detailCursor {
			p.lines = append(p.lines, rowSelectedStyle.Render(pad("▸ "+cells, inner)))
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
		if lines := m.userNotice(m.messageErr, m.messageError, dialogWidth(width, 72)); lines != nil {
			return append([]string{""}, lines...)
		}
		if status := m.messageStatus(); status != "" {
			return []string{"", status}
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
		f.lines = []string{"User: " + clean(strings.TrimSpace(m.nameInput.Value())), "Bucket: " + clean(m.pendingBucket), "", "Choose the access:"}
		for _, line := range strings.Split(strings.TrimSuffix(permissionChoices(), "\n"), "\n") {
			if p, ok := permissionKey(line[1:2]); ok && p == m.pendingPermission {
				f.lines = append(f.lines, rowSelectedStyle.Render(pad("▸ "+line, inner)))
				continue
			}
			f.lines = append(f.lines, "  "+line)
		}
		f.hints = []keyHint{{"1/2/3", "choose"}, {"Esc", "back"}}
	case usersCreateReview:
		f.step = 4
		f.lines = append(f.lines, "Review the new user:", "")
		f.lines = append(f.lines, kvBlock([]kv{{"Username", clean(m.nameInput.Value())}, {"Bucket", clean(m.pendingBucket)}, {"Access", permissionLabel(m.pendingPermission)}})...)
		f.lines = append(f.lines, "", dimStyle.Render("Creates the IAM user, its s3m policy and one access key."))
		f.hints = []keyHint{{"Enter", "Create user"}, {"Esc", "back"}}
		if m.partialCreate {
			f.lines = append(f.lines, "", "Creation stopped after creating the user.", "Review the existing user in IAM.", "Do not repeat Create.")
			f.hints = []keyHint{{"Esc", "back"}}
		}
		if m.mutating {
			f.hints = []keyHint{{"Esc", "cancel and wait"}}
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
	if create && m.messageError {
		if isDenial(m.messageErr) {
			head = append(head, noticeLinesHint(noticeTitle, denialLines(m.messageErr, ""), inner, m.detailsKey())...)
		} else if line := strings.TrimSuffix(m.errorNotice(m.message, true, m.messageErr), "\n"); line != "" {
			head = append(head, truncate(line, inner))
		}
	}
	if m.pickerErr != nil {
		if isDenial(m.pickerErr) {
			head = append(head, noticeLinesHint(noticeTitle, denialLines(m.pickerErr, ""), inner, m.detailsKey())...)
		} else {
			head = append(head, truncate(strings.TrimSuffix(m.errorNotice("Error: "+errorLine(m.pickerErr), true, m.pickerErr), "\n"), inner))
		}
	}
	return append(head, strings.TrimSuffix(m.pickerFilter.view(len(m.bucketIndices()), len(m.availableBuckets)), "\n"))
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
	case len(indices) == 0 && m.pickerErr != nil && len(m.availableBuckets) == 0:
		return append(lines, viewBucketsUnavailable(m.pickerErr))
	case len(indices) == 0:
		return append(lines, "No matching buckets. Clear the filter or create a bucket.")
	}
	nameWidth := max(10, inner-2-2-14)
	start, end := userBounds(m.pickerCursor, m.pickerOffset, len(indices), m.pickerRows())
	for row := start; row < end; row++ {
		b := m.availableBuckets[indices[row]]
		line := pad(middleTruncate(b.label(), nameWidth), nameWidth) + "  " + clean(b.region)
		if row == m.pickerCursor {
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+line, inner)))
			continue
		}
		lines = append(lines, "  "+line)
	}
	return append(lines, dimStyle.Render(fmt.Sprintf("Showing %d-%d of %d", start+1, end, len(indices))))
}

// pickerHints are a bucket picker's keys.
func (m usersModel) pickerHints() []keyHint {
	if hints := filterHints(m.pickerFilter); hints != nil {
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
		f.lines = append([]string{"User: " + clean(m.detailUser), "Bucket: " + clean(m.pendingBucket), ""}, strings.Split(strings.TrimSuffix(permissionChoices(), "\n"), "\n")...)
		f.hints = []keyHint{{"1/2/3", "choose"}, {"Esc", "back"}}
		return f
	}
	f.lines = m.bucketPickerLines(false)
	f.hints = m.pickerHints()
	return f
}

// detailDialog is the permission choice over the access list.
func (m usersModel) detailDialog() (title, body, footer string) {
	return "Choose permission", "Bucket: " + clean(m.pendingBucket) + "\nCurrent: " + permissionLabel(m.pendingOld) + "\n\n" + strings.TrimSuffix(permissionChoices(), "\n"), "1/2/3: choose  esc: back"
}

// detailExtra is the status and notice under a users dialog.
func (m usersModel) detailExtra() string {
	extra := ""
	if status := m.detailStatus(); status != "" {
		extra += "\n\n" + status
	}
	return extra + m.userDialogNotice(m.detailErr, m.detailError)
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
		lines := []string{"User: " + clean(m.detailUser), "Bucket: " + clean(m.pendingBucket), "Current: " + permissionLabel(m.pendingOld)}
		if m.mode == usersDetailConfirmRemove || m.pendingAction == "remove" {
			lines = append(lines, "Requested: Remove bucket access")
			return confirmSpec{tier: confirm.TypeYes, title: "Remove access", action: "Remove access", lines: lines}
		}
		lines = append(lines, "Requested: "+permissionLabel(m.pendingPermission))
		if m.pendingAction == "add" {
			// A new grant is safe: a review is enough.
			return confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: lines}
		}
		return confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: lines}
	case usersKeyReview, usersKeyDelete:
		lines := strings.Split(m.keyDialogBody(), "\n")
		switch m.keyAction {
		case "create":
			return confirmSpec{tier: confirm.Review, title: "Create access key", action: "Create key", lines: lines}
		case "activate":
			return confirmSpec{tier: confirm.Review, title: "Activate access key", action: "Activate key", lines: lines}
		case "deactivate":
			return confirmSpec{tier: confirm.TypeYes, title: "Deactivate access key", action: "Deactivate key", lines: lines}
		case "delete":
			return confirmSpec{tier: confirm.TypeName, title: "Delete access key", action: "Delete key", want: lastFour(m.keyTarget.AccessKeyID), lines: lines}
		}
	}
	return confirmSpec{tier: confirm.TypeYes, title: "Confirm", action: "Apply"}
}

func (m usersModel) keyDialogBody() string {
	var s string
	if m.keyAction == "create" {
		s = "Create new key. Existing keys remain active.\n\n1. Save or copy the new secret.\n2. Update dependent applications.\n3. Select the old key and explicitly deactivate it.\n4. Verify applications before deleting the old key."
	} else {
		s = fmt.Sprintf("Selected key: %s\nCurrent status: %s\nAction: %s", clean(m.keyTarget.AccessKeyID), clean(m.keyTarget.Status), m.keyAction)
		if m.currentSessionKeyID != "" && m.keyTarget.AccessKeyID == m.currentSessionKeyID {
			s += "\n" + warningStyle.Render("This key is used by the current session. Access may stop.")
		}
		if m.keyAction == "deactivate" {
			s += "\nConfirm dependent applications use a replacement.\nYou can reactivate this key if needed."
		}
		if m.keyAction == "delete" {
			s += "\nVerify the replacement works before deleting this key.\nDeletion cannot be reversed. To confirm, type the key ID's last 4 characters."
		}
	}
	return s
}

// userDialogNotice is a permission notice inside a 64-column dialog, or "".
func (m usersModel) userDialogNotice(err error, isError bool) string {
	width, _ := m.size()
	lines := m.userNotice(err, isError, dialogWidth(width, 64))
	if lines == nil {
		return ""
	}
	return "\n\n" + strings.Join(lines, "\n")
}

func (m usersModel) viewKeys() string {
	width, height := m.size()
	inner := innerWidth(width)
	p := panel{tabs: []string{"Access keys · " + clean(m.detailUser)}, keepLast: true, status: m.detailStatus(), notice: m.userNotice(m.detailErr, m.detailError, width),
		hints: permittedHints([]keyHint{{"c", "create key"}, {"t", "toggle active"}, {"x", "delete"}, {"r", "refresh"}, {"Esc", "back"}, {"?", "commands"}}, screenIDUserKeys, m.record, "", "")}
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
	start, end := userBounds(m.keyCursor, m.keyOffset, len(m.keys), m.rows())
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
		if row == m.keyCursor {
			p.lines = append(p.lines, rowSelectedStyle.Render(pad("▸ "+pad(id, idWidth)+"  "+pad(ansi.Strip(stateDot(state))+" "+status, 10)+"  "+created, inner)))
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
	lines := kvBlock([]kv{{"User", clean(m.creds.username)}, {"Access key ID", clean(m.creds.accessKeyID)}, {"Secret", secret}})
	lines = append(lines, "", warningStyle.Render("Save this secret now. It cannot be retrieved later."))
	if m.creds.returnKeys {
		lines = append(lines, "Existing keys remain active. Update applications first.")
	}
	for _, line := range []string{strings.TrimSuffix(m.errorNotice(m.creds.saveError, true, m.creds.saveErr), "\n"), strings.TrimSuffix(m.notice(m.creds.message, false), "\n")} {
		if line != "" {
			lines = append(lines, strings.Split(wrapPopupText(line, inner), "\n")...)
		}
	}
	if m.creds.saved {
		lines = append(lines, strings.Split(wrapPopupText("Saved: "+clean(m.creds.savePath), inner), "\n")...)
	}
	f := popupFrame{title: "New credentials", size: popupMedium, tone: popupWarn, keepLast: true, cursor: -1, offset: m.dialogOffset,
		hints: []keyHint{{"v", "reveal"}, {"c", "copy"}, {"s", "save"}, {"a", "captured"}, {"Enter", "done"}}}
	if m.creds.revealed {
		f.hints[0].label = "hide"
	}
	switch {
	case m.creds.confirmExit:
		lines = append(lines, "", warningStyle.Render(secretGoneWarning+" Leave without saving?"), "Confirm you captured the secret before leaving.")
		f.hints = []keyHint{{"a", "I captured it, close"}, {"Esc", "stay"}}
	case m.creds.editingPath:
		m.creds.pathInput.Width = max(8, inner-4)
		lines = append(lines, "", "Save to a new file (existing files stay unchanged):", m.creds.pathInput.View())
		f.hints = []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
		if m.creds.discard.asking {
			f.status = m.creds.discard.status()
			f.hints = discardHints
		}
	case !m.creds.saved:
		lines = append(lines, strings.Split(wrapPopupText("Save destination: "+clean(m.creds.savePath), inner), "\n")...)
	}
	if m.creds.warned && !m.creds.confirmExit && !m.creds.editingPath {
		f.status = warningStyle.Render(secretGoneWarning + " Press Enter to close.")
	}
	f.lines = lines
	return f
}
