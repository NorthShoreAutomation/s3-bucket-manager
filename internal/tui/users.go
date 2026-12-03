package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

type userItem struct {
	name          string
	keyCount      int
	created       string
	keyCountKnown bool
}

// usersMode is the users screen showing. The dialogs open over it in
// usersModel.popup.
type usersMode int

const (
	usersList      usersMode = iota // the managed users
	usersShowCreds                  // a new key's credentials, over the list or the keys
	usersDetail                     // a user's bucket access
	usersKeys                       // a user's access keys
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
	list          userList
	width, height int
	mode          usersMode
	confirmField  confirmField // the typed text of the open confirmation
	// message is the users list status line when it shows no error.
	message string
	// note is a boxed note under the users list (a refresh's self-read
	// note); detailNote is the same under a user's access.
	note, detailNote string
	creds            credentialsModel
	detail           userAccess
	// detailMessage is the access and keys status line when it shows no error.
	detailMessage string
	// mutation is the change on its way; Esc or Ctrl+C asks to cancel it.
	mutation task
	keys     keyManager
	// popup is the dialog open over the screen, or nil.
	popup usersPopup
	// credsOffset is how far the credentials popup is scrolled.
	credsOffset int
	// errs holds the failures on the list line (errUserList, errUserAction),
	// the detail line (errUserDetail) and the bucket picker (errUserPicker).
	errs errorSet
}

// newUsers builds the users screens for client, reading the session's
// access from record.
func newUsers(client *awsClient.Client, record *sessionAccess) usersModel {
	m := usersModel{client: client, record: record, confirmField: newConfirmField(), list: userList{loading: true}}
	if client != nil {
		m.keys.sessionKeyID = client.CurrentAccessKeyID
	}
	return m
}

// usersPopup is a dialog open over a users screen. At most one is open,
// in usersModel.popup; the screen under it stays as it was.
type usersPopup interface {
	// update handles a key. It returns the popup to keep open, or nil to
	// close it, and may change m: start a change, or set a status line.
	update(m *usersModel, msg tea.KeyMsg) (usersPopup, tea.Cmd)
	// view draws the popup over m's screen.
	view(m usersModel) string
	// visibleError is the failure behind the popup's error line, or nil.
	visibleError(m usersModel) error
	// typing reports whether the popup takes "!" as typed text, so ctrl+o
	// opens error details.
	typing(m usersModel) bool
}

// pageKey scrolls a dialog's body a page on PgUp or PgDn, and reports
// whether msg was one of them.
func (m usersModel) pageKey(offset *int, msg tea.KeyMsg) bool {
	page := max(1, m.height-3)
	switch msg.String() {
	case "pgdown":
		*offset += page
	case "pgup":
		*offset = max(0, *offset-page)
	default:
		return false
	}
	return true
}

// screenID is the screen whose Commands panel m opens, or screenNone
// while a dialog is open.
func (m usersModel) screenID() screenID {
	if m.popup != nil {
		return screenNone
	}
	switch m.mode {
	case usersList:
		return screenIDUsers
	case usersDetail:
		return screenIDUserAccess
	case usersKeys:
		return screenIDUserKeys
	}
	return screenNone
}

func (m usersModel) ownsInput() bool {
	return m.popup != nil || m.mutation.running || m.list.filter.active || m.detail.filter.active || (m.mode != usersList && m.mode != usersDetail)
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
	if m.popup != nil {
		return m.popup.visibleError(m)
	}
	switch m.mode {
	case usersShowCreds:
		return detailsOf(m.creds.saveErr)
	case usersList:
		return detailsOf(m.messageErr())
	case usersDetail, usersKeys:
		return detailsOf(m.detailErr())
	}
	return nil
}

// detailsKey opens error details: "!", or ctrl+o while a text field has
// focus and takes "!" as a character.
func (m usersModel) detailsKey() string {
	switch {
	case m.list.filter.active, m.detail.filter.active:
		return "ctrl+o"
	case m.popup != nil && m.popup.typing(m):
		return "ctrl+o"
	case m.mode == usersShowCreds && m.creds.editingPath:
		return "ctrl+o"
	}
	return "!"
}

// detailsFor is the error key k opens the details of, or nil: the visible
// error, when k is the details key and no change is running.
func (m usersModel) detailsFor(k tea.KeyMsg) error {
	if m.mutation.running {
		return nil
	}
	if err := m.visibleError(); err != nil && isDetailsKey(k.String(), m.detailsKey()) {
		return err
	}
	return nil
}

// resize sets the size of the area under the top bar.
func (m *usersModel) resize(width, height int) { m.width, m.height = width, height }

// setStatus shows text on the users list line.
func (m *usersModel) setStatus(text string) { m.setMessage(text) }

// show is the users screen coming into view: the list loads the first
// time.
func (m *usersModel) show() tea.Cmd {
	if len(m.list.items) > 0 {
		return nil
	}
	return m.init()
}

// leavesOn reports whether k leaves the users screens for the buckets:
// Esc, ← or h on the list with nothing open, typed or filtered.
func (m usersModel) leavesOn(k tea.KeyMsg) bool {
	switch k.String() {
	case "esc", "left", "h":
		return m.mode == usersList && !m.ownsInput() && m.list.filter.query == ""
	}
	return false
}

// reloadAccess reloads the open user's bucket access, after a bucket's
// access changed; nothing when no user is open.
func (m usersModel) reloadAccess() (usersModel, tea.Cmd) {
	if m.detail.user == "" {
		return m, nil
	}
	return m.loadAccess()
}

// blockQuit reports whether quitting now would lose new credentials not
// yet saved, and if so asks on the screen to save them first.
func (m *usersModel) blockQuit() bool {
	if m.mode != usersShowCreds || m.creds.secretKey == "" {
		return false
	}
	m.creds.message = "Save the new credentials before quitting."
	return true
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
	if key, ok := msg.(tea.KeyMsg); ok && !isDetailsKey(key.String(), m.detailsKey()) {
		// An action's denial notice clears on the next key; a denied list
		// stays explained in place of the list.
		if m.popup == nil && m.mode == usersList && isDenial(m.messageErr()) && len(m.list.items) > 0 {
			m.setMessage("")
		}
		if m.popup == nil && (m.mode == usersDetail && m.detail.known || m.mode == usersKeys && m.keys.known) && isDenial(m.detailErr()) {
			m.setDetailMessage("")
		}
	}
	updated, cmd := m.updateContent(msg)
	if updated.mode != previousMode {
		updated.credsOffset = 0
	}
	return updated, cmd
}

func (m usersModel) updateContent(msg tea.Msg) (usersModel, tea.Cmd) {
	switch msg := msg.(type) {
	case usersResultMsg:
		return m.applyResult(msg)
	case tea.KeyMsg:
		if m.mutation.running {
			if msg.String() == "esc" || msg.String() == "ctrl+c" {
				m.cancel()
			}
			return m, nil
		}
		if m.popup != nil {
			next, cmd := m.popup.update(&m, msg)
			m.popup = next
			return m, cmd
		}
		switch m.mode {
		case usersList:
			return m.updateList(msg)
		case usersShowCreds:
			return m.updateShowCreds(msg)
		case usersDetail:
			return m.updateDetail(msg)
		case usersKeys:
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
		return m.applyList(r)
	case resultAccess:
		return m.applyAccess(r)
	case resultBuckets:
		switch p := m.popup.(type) {
		case newUserWizard:
			m.popup = p.applyBuckets(&m, r)
		case accessEdit:
			m.popup = p.applyBuckets(&m, r)
		}
	case resultPermission:
		return m.applyPermission(r)
	case resultCreate, resultNewKey:
		if !m.mutation.current(r.id) {
			return m, nil
		}
		m.mutation.finish()
		if r.err != nil && r.key == nil {
			m.setMessageError("", r.err)
			if r.kind == resultNewKey {
				m.setDetailError(r.err)
			}
			if w, ok := m.popup.(newUserWizard); ok {
				var partial *awsClient.PartialUserCreationError
				w.partial = errors.As(r.err, &partial)
				m.popup = w
			}
			return m, nil
		}
		if r.key != nil {
			m.creds = newCredentials(r.username, r.key.AccessKeyID, r.key.SecretAccessKey)
			m.creds.returnKeys = r.kind == resultNewKey
			m.creds.note = r.note
			m.popup = nil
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
		return m.applyKeys(r)
	case resultKeyChange:
		return m.applyKeyChange(r)
	case resultRefresh, resultDelete:
		return m.applyListChange(r)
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

// filterLine is the filter shown above a list, or "" when none is set.
func filterLine(f userFilter, count, total int) string {
	if f.query == "" && !f.active {
		return ""
	}
	return f.view(count, total)
}

func (m usersModel) view() string {
	if m.popup != nil {
		return m.popup.view(m)
	}
	switch m.mode {
	case usersShowCreds:
		return m.viewCredentials()
	case usersDetail:
		return m.viewDetail()
	case usersKeys:
		return m.viewKeys()
	}
	return m.viewList()
}

// detailChrome is a user's bucket access or keys panel without its body:
// its title, status and pinned notice.
func (m usersModel) detailChrome(title string, width int) panel {
	return panel{tabs: []string{title + " · " + clean(m.detail.user)}, keepLast: true, status: m.detailStatus(),
		notice: denialNotice(m.detailErr(), "", innerWidth(width), m.detailsKey()), note: noteBox(m.detailNote, innerWidth(width))}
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
