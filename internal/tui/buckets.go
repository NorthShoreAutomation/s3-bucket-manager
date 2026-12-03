package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/model"
)

type bucketItem struct {
	name          string
	region        string
	isPublic      bool
	objects       int64
	sizeBytes     int64
	created       string
	statsKnown    bool
	accessKnown   bool
	statsUpdated  time.Time
	managedPublic bool
	// managedCustomised: the root grant is public but was edited outside s3m.
	managedCustomised bool
	policyKnown       bool
	statsChecked      bool   // a statistics read has finished
	statsErr          error  // why statistics are unknown, if a read failed
	access            string // access level from a fallback source; empty when unknown
}

type bucketsMode int

const (
	bucketsList                   bucketsMode = iota
	bucketsCreate                             // typing a new bucket name
	bucketsConfirmDeleteNonEmpty              // type the bucket name to delete it and its contents
	bucketDetail                              // viewing a single bucket's details
	bucketDetailAddFolder                     // typing a new folder name while browsing inside a prefix
	bucketDetailConfirm                       // confirm a file delete, an access or a public change
	bucketDetailDeleteFolder                  // type the folder name to delete it
	bucketDetailDeleteSelection               // type "delete N items" to delete the selection
	bucketDetailPickUser                      // selecting a user to add
	bucketDetailPickPerm                      // choosing permission level for new user
	bucketDetailConfirmRemoveUser             // type yes to remove a user's access
	bucketsOpenByName                         // typing a bucket name to open
)

type bucketsModel struct {
	fullBuckets          []bucketItem
	filterInput          textinput.Model
	filterActive         bool
	filterScope          filterScope
	errs                 errorSet // see errorScope
	partialBucketCreated bool
	errView              *errorDetailsView // the open error details
	// popup is the popup over the bucket screen, or nil. It gets keys and
	// messages first.
	popup bucketPopup
	// The latest read of each kind; older results are dropped.
	listLoad    latest
	access      *sessionAccess // shared with App; written only in Update
	checks      *checker       // eager checks of this session
	focusPause  latest         // the latest folder-focus pause
	filterPause latest         // the latest bucket-filter pause
	// open is the bucket the detail view shows; zero on the list.
	open openBucket
	// The changes on their way: a single change, a transfer, a bulk delete.
	mutation   task
	transfer   transferRun
	bulkDelete bulkDelete
	// confirm is the open confirmation of the confirm modes.
	confirm          confirmation
	quitAfterCancel  bool
	deleteBucket     bucketItem
	userPickerSource []userItem
	userPickerFilter userFilter
	// discard asks before Esc drops a typed bucket, folder or open name.
	discard discardPrompt
	// permFromPicker is set when the permission choice is step 2 of
	// assigning a user picked from the list: Esc goes back to the list.
	permFromPicker bool
	dialogOffset   int
	client         *awsClient.Client
	items          []bucketItem
	list           listState // the bucket list
	loading        bool
	width          int
	height         int
	mode           bucketsMode
	nameInput      textinput.Model
	message        string
	spinner        spinner.Model

	// Detail view fields
	prefixInput   textinput.Model // for adding new prefixes
	detailMessage string          // status message in detail view
	accessNote    string          // boxed note on Access: the self-read note of the last edit
	// accessNoteErr is the users reload failure that followed the save the
	// note belongs to: only its notice carries the note.
	accessNoteErr error

	// Bucket user access
	availableUsers []userItem // for the user picker (managed users not yet assigned)
	userPicker     listState
	pendingUser    string // user selected in picker, awaiting permission

	// files is the open bucket's Files tab.
	files fileBrowser

	// directBucket is true when the app was launched with --bucket, so the
	// bucket list is unreachable and esc from the detail view should quit.
	directBucket bool

	copyText func(string) error // clipboard writer; nil uses the system clipboard
	// Open bucket by name (o).
	openInput     textinput.Model
	openResolving bool
	openLoad      latest

	// Bucket list without s3:ListAllMyBuckets: built from the own s3m policy
	// and the remembered buckets.
	listDenied      bool
	listDeniedErr   error // the ListBuckets denial, kept for ! details
	listNote        string
	ownBuckets      []model.BucketAccess
	recent          []recentBucket
	knownRegions    map[string]string
	regionRequested map[string]bool
}

func newBucketsModel(client *awsClient.Client) bucketsModel {
	ti := textinput.New()
	ti.Placeholder = "my-bucket-name"
	ti.CharLimit = 63
	pi := textinput.New()
	pi.Placeholder = "prefix-name/"
	pi.CharLimit = 200
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = spinnerStyle
	oi := textinput.New()
	oi.Placeholder = "bucket-name or s3://bucket/path"
	oi.CharLimit = 255
	return bucketsModel{
		client:          client,
		nameInput:       ti,
		confirm:         confirmation{field: newConfirmField()},
		prefixInput:     pi,
		loading:         true,
		spinner:         sp,
		filterInput:     textinput.New(),
		access:          newSessionAccess(),
		checks:          newChecker(),
		knownRegions:    map[string]string{},
		regionRequested: map[string]bool{},
		openInput:       oi,
	}
}

// init loads the bucket list.
func (m *bucketsModel) init() tea.Cmd {
	request, client := m.listLoad.next(), m.client
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		ctx := context.Background()
		buckets, err := client.ListBuckets(ctx)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errBuckets, request: request}
		}
		items := make([]bucketItem, len(buckets))
		for i, b := range buckets {
			items[i] = bucketItem{
				name:        b.Name,
				region:      b.Region,
				isPublic:    b.IsPublic,
				accessKnown: b.AccessKnown,
				created:     b.CreationDate.Format("2006-01-02"),
			}
		}
		return bucketsLoadedMsg{buckets: items, request: request}
	})
}

// loadBucketStatsCmd returns a command that fetches CloudWatch stats for all
// buckets concurrently. Each bucket's stats arrive as a separate bucketStatsMsg
// so the UI updates progressively.
func (m bucketsModel) loadBucketStatsCmd() tea.Cmd {
	cmds := make([]tea.Cmd, 0, len(m.items))
	for _, b := range m.items {
		name, region := b.name, b.region
		cmds = append(cmds, func() tea.Msg {
			ctx := context.Background()
			stats, err := m.client.GetBucketStats(ctx, name, region)
			return bucketStatsMsg{
				name:      name,
				objects:   stats.ObjectCount,
				sizeBytes: stats.SizeBytes,
				known:     err == nil && stats.Known,
				updated:   stats.UpdatedAt,
				err:       err,
			}
		})
	}
	return tea.Batch(cmds...)
}

func (m bucketsModel) update(msg tea.Msg) (bucketsModel, tea.Cmd) {
	previousMode := m.mode
	if key, ok := msg.(tea.KeyMsg); ok {
		m.clearActionDenial(key.String())
	}
	updated, cmd := m.updateContent(msg)
	if updated.mode != previousMode {
		updated.dialogOffset = 0
		updated.discard = discardPrompt{}
	}
	return updated, cmd
}

func (m bucketsModel) updateContent(msg tea.Msg) (bucketsModel, tea.Cmd) {
	if key, ok := msg.(tea.KeyMsg); ok && m.errView != nil {
		if m.errView.update(key) {
			m.errView = nil
		}
		return m, nil
	}
	if m.popup != nil {
		updated, cmd, handled := m.updatePopup(msg)
		if handled {
			return updated, cmd
		}
		m = updated
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.mode == bucketsOpenByName {
		return m.updateOpenByName(key)
	}
	if key, ok := msg.(tea.KeyMsg); ok && !m.filterActive && !m.userPickerFilter.active && !m.mutation.running {
		if err := m.visibleError(); err != nil && isDetailsKey(key.String(), m.detailsKey()) {
			m.openErrorDetails(err)
			return m, nil
		}
	}
	if key, ok := msg.(tea.KeyMsg); ok && (m.mode != bucketsList && m.mode != bucketDetail && m.mode != bucketDetailPickUser || m.mode == bucketDetail && m.open.tab == tabDetails) {
		if key.String() == "pgdown" {
			m.dialogOffset += max(1, m.height-6)
			return m, nil
		}
		if key.String() == "pgup" {
			m.dialogOffset = max(0, m.dialogOffset-max(1, m.height-6))
			return m, nil
		}
	}
	if msg, ok := msg.(tea.KeyMsg); ok {
		if m.filterActive {
			return m.updateFilter(msg)
		}
		if msg.String() == "esc" && m.filterScope != filterNone && !m.ownsInput() {
			m.clearFilter()
			return m, nil
		}
		if msg.String() == "/" && (m.mode == bucketsList || m.mode == bucketDetail && m.open.tab == tabFiles) && !m.ownsInput() {
			cmd := m.beginFilter()
			return m, cmd
		}
		if m.mutation.running {
			if msg.String() == "esc" || msg.String() == "ctrl+c" {
				m.mutation.requestCancel()
			}
			return m, nil
		}
	}

	switch msg := msg.(type) {
	case bucketErrorMsg:
		if !m.matchesError(msg) {
			return m, nil
		}
		if msg.kind == errBuckets && deniedListBuckets(msg.err) {
			// Not an error to show: the list is built from other sources.
			m.listDenied = true
			m.listDeniedErr = msg.err
			m.loading = false
			m.message = ""
			m.errs.clear(errBuckets)
			cmd := m.refreshFallbackList()
			return m, cmd
		}
		var forget tea.Cmd
		if msg.kind == errBrowse {
			forget = m.forgetIfGone(msg.bucket, msg.prefix, msg.err)
		}
		m.errs.set(msg.kind, msg.err)
		if msg.kind == errAccess {
			// The policy may have been saved before the failure: its
			// self-read note still applies.
			m.accessNote = msg.note
			m.accessNoteErr = nil
			if msg.note != "" {
				m.accessNoteErr = msg.err
			}
		}
		if msg.kind == errPrefixes {
			m.open.bucket.policyKnown = false
			m.open.policyNote = ""
		}
		if msg.kind == errFolder {
			m.mode = bucketDetailAddFolder
		}
		if msg.kind == errCreate {
			var partial *awsClient.PartialBucketCreationError
			m.partialBucketCreated = errors.As(msg.err, &partial)
		}
		if msg.kind == errDeleteBucket && m.bulkDelete.current(msg.task) {
			m.loading = false
			m.bulkDelete.finish()
			m.message = "Bucket deletion stopped. Completed deletions remain. " + m.bulkDelete.progress
			if m.bulkDelete.removed > 0 && !errors.Is(msg.err, context.Canceled) {
				// The bucket the delete was started for, carried in its
				// error: r may have reloaded the list and moved the cursor.
				name := msg.bucket
				if name == "" {
					name = m.deleteBucket.name
				}
				m.errs.set(errDeleteBucket, &stoppedDeleteError{bucket: name, removed: m.bulkDelete.removed, err: msg.err})
			}
			return m, nil
		}
		if msg.kind == errCreate {
			m.mode = bucketsCreate
		}
		updated, cmd := m.failRun(msg.err, msg.task)
		return updated, tea.Batch(cmd, forget)

	case bucketsLoadedMsg:
		if !m.listLoad.current(msg.request) {
			return m, nil
		}
		focused := m.cursorItem().name
		m.listDenied = false
		m.listDeniedErr = nil
		m.listNote = ""
		m.fullBuckets = append([]bucketItem{}, msg.buckets...)
		m.items = msg.buckets
		if m.filterScope == filterBuckets {
			m.applyFilter()
		}
		for i, item := range m.items {
			if item.name == focused {
				m.list.cursor = i
				break
			}
		}
		m.errs.clear(errBuckets)
		m.loading = false
		m.message = ""
		m.bulkDelete.progress = ""
		if m.list.cursor >= len(m.items) {
			m.list.cursor = max(0, len(m.items)-1)
		}
		// Kick off background stats fetch (CloudWatch) and list checks - list renders immediately
		return m, tea.Batch(m.loadBucketStatsCmd(), m.checkBucketList())

	case bucketDeleteCompleteMsg:
		if !m.bulkDelete.current(msg.task) {
			return m, nil
		}
		m.loading = true
		m.bulkDelete.finish()
		m.errs.clear(errDeleteBucket)
		m.message = msg.message
		m.bulkDelete.progress = ""
		cmd := m.init()
		return m, cmd
	case bucketStatsMsg:
		for i := range m.fullBuckets {
			if m.fullBuckets[i].name == msg.name {
				m.fullBuckets[i].objects = msg.objects
				m.fullBuckets[i].sizeBytes = msg.sizeBytes
				m.fullBuckets[i].statsKnown = msg.known
				m.fullBuckets[i].statsUpdated = msg.updated
				m.fullBuckets[i].statsChecked = true
				m.fullBuckets[i].statsErr = msg.err
			}
		}
		if m.open.bucket.name == msg.name {
			b := &m.open.bucket
			b.objects, b.sizeBytes, b.statsKnown, b.statsUpdated, b.statsChecked, b.statsErr = msg.objects, msg.sizeBytes, msg.known, msg.updated, true, msg.err
		}
		for i := range m.items {
			if m.items[i].name == msg.name {
				m.items[i].objects = msg.objects
				m.items[i].sizeBytes = msg.sizeBytes
				m.items[i].statsKnown = msg.known
				m.items[i].statsUpdated = msg.updated
				m.items[i].statsChecked = true
				m.items[i].statsErr = msg.err
				break
			}
		}
		return m, nil

	case operationDoneMsg:
		if !m.mutation.current(msg.task) && !m.bulkDelete.current(msg.task) {
			return m, nil
		}
		m.mutation.finish()
		m.errs.clear(mutationErrorKinds...)
		m.message = msg.message
		m.setDetailMessage(msg.message)
		m.bulkDelete.progress = ""
		m.bulkDelete.finish()
		// If we were browsing files, reload the current directory
		if m.mode == bucketDetail || m.mode == bucketDetailConfirm || m.files.prefix != "" || len(m.files.items) > 0 {
			m.mode = bucketDetail
			m.loading = true
			if m.open.tab == tabAccess {
				cmd := tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
				return m, cmd
			}
			cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
			return m, cmd
		}
		m.mode = bucketsList
		cmd := m.init()
		return m, cmd

	case deleteProgressMsg, folderDeleteProgressMsg, selectionDeleteProgressMsg:
		return m.updateDeleteMsg(msg)

	case prefixesLoadedMsg, bucketUsersLoadedMsg, userPickerLoadedMsg, bucketAccessUpdatedMsg:
		return m.updateAccessMsg(msg)

	case browseLoadedMsg, browseFolderCreatedMsg, folderCountedMsg, folderFocusMsg:
		return m.updateFilesMsg(msg)

	case directBucketMetadataLoadedMsg:
		if m.currentBucketName() != msg.bucket.name || !m.open.metadataLoad.current(msg.request) {
			return m, nil
		}
		msg.bucket.policyKnown = m.open.bucket.policyKnown
		msg.bucket.managedPublic = m.open.bucket.managedPublic
		msg.bucket.managedCustomised = m.open.bucket.managedCustomised
		msg.bucket.access = m.open.bucket.access
		m.open.bucket = msg.bucket
		return m, nil

	case recentLoadedMsg:
		m.recent = msg.buckets
		cmd := m.refreshFallbackList()
		return m, cmd

	case bucketRegionMsg:
		m.setRegion(msg.name, msg.region)
		if bucket, _ := m.openScope(); bucket == "" {
			return m, m.checkBucketList()
		}
		return m, nil

	case filterPauseMsg:
		if !m.filterPause.current(msg.id) || m.mode != bucketsList {
			return m, nil
		}
		return m, m.checkBucketList()

	case bucketOpenResolvedMsg:
		return m.openResolved(msg)

	case downloadDoneMsg, uploadDoneMsg, urlUploadDoneMsg, urlUploadErrMsg, transferTickMsg:
		return m.updateTransferMsg(msg)

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}

	case tea.KeyMsg:
		switch m.mode {
		case bucketsList:
			return m.updateList(msg)
		case bucketsCreate:
			return m.updateCreate(msg)
		case bucketsConfirmDeleteNonEmpty:
			return m.updateConfirmDeleteNonEmpty(msg)
		case bucketDetail:
			return m.updateDetail(msg)
		case bucketDetailAddFolder:
			return m.updateBrowseAddFolder(msg)
		case bucketDetailConfirm, bucketDetailConfirmRemoveUser:
			return m.updateDetailConfirm(msg)
		case bucketDetailDeleteFolder:
			return m.updateDeleteFolder(msg)
		case bucketDetailDeleteSelection:
			return m.updateDeleteSelection(msg)
		case bucketDetailPickUser:
			return m.updateBucketDetailPickUser(msg)
		case bucketDetailPickPerm:
			return m.updateBucketDetailPickPerm(msg)
		case bucketsOpenByName:
			return m.updateOpenByName(msg)
		}
	}
	return m, nil
}

// busy reports whether a change, transfer, bulk delete or URL upload is on
// its way.
func (m bucketsModel) busy() bool {
	u := m.activeURLUpload()
	return m.mutation.running || m.transfer.running || m.bulkDelete.running || u != nil && u.Active()
}

// cancel asks everything on its way to stop.
func (m *bucketsModel) cancel() tea.Cmd {
	m.mutation.requestCancel()
	m.transfer.requestCancel()
	m.bulkDelete.requestCancel()
	if u := m.activeURLUpload(); u != nil {
		updated, cmd := u.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m.popup = &updated
		return cmd
	}
	return nil
}

// cancelling reports whether a cancelled change is still winding down.
func (m bucketsModel) cancelling() bool {
	return m.mutation.cancelling || m.transfer.cancelling || m.bulkDelete.cancelling
}

// failRun ends the running change, transfer or bulk delete after err.
// failRun handles a failure: it ends the task with id when one is
// running, and stops the loading spinners either way.
func (m bucketsModel) failRun(err error, id uint64) (bucketsModel, tea.Cmd) {
	if m.mutation.current(id) {
		m.mutation.finish()
	}
	m.loading = false
	m.open.usersLoading = false
	wasTransfer := m.transfer.current(id)
	if wasTransfer {
		if failed := m.transfer.failedReview; !errors.Is(err, context.Canceled) && failed != nil {
			failed.err = err
			m.popup = failed
		}
		m.transfer.end()
	}
	if wasTransfer && errors.Is(err, context.Canceled) {
		m.errs.clear(errTransfer)
		m.setDetailMessage("Cancelled")
		return m, nil
	}
	if m.bulkDelete.current(id) {
		completed := m.bulkDelete.progress
		m.bulkDelete.finish()
		m.files.selected = nil
		m.bulkDelete.progress = ""
		m.setDetailMessage("Delete stopped. " + completed)
		m.errs.clear(errOther)
		var stopped error = &annotatedError{prefix: completed + "; ", err: err}
		if m.bulkDelete.removed > 0 {
			// The popup states the count itself.
			stopped = &stoppedDeleteError{removed: m.bulkDelete.removed, err: err}
		}
		m.errs.set(errDelete, stopped)
		if errors.Is(err, context.Canceled) {
			m.setDetailMessage("Delete cancelled. " + completed)
			m.errs.clear(errDelete)
		}
		m.loading = true
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd
	}
	return m, nil
}

func (m bucketsModel) updateList(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.loading && msg.String() != "r" {
		return m, nil
	}
	if m.list.move(msg.String(), len(m.items), m.visibleRows()) {
		return m, m.checkBucketList()
	}
	switch msg.String() {
	case "c":
		m.errs.clear(errCreate)
		m.mode = bucketsCreate
		m.nameInput.SetValue("")
		m.nameInput.Focus()
		return m, textinput.Blink
	case "o":
		return m.beginOpenByName()
	case "x":
		if m.bulkDelete.running {
			// deleteBucket names the running delete until it ends.
			m.message = "A bucket deletion is still running. Wait for it to finish."
			return m, nil
		}
		if len(m.items) > 0 {
			m.errs.clear(errDeleteBucket)
			m.deleteBucket = m.items[m.list.cursor]
			return m, m.ask(bucketsConfirmDeleteNonEmpty, m.deleteBucketSpec(), nil)
		}
	case "r":
		m.loading = true
		cmd := m.init()
		return m, cmd
	case "enter", "right", "l":
		if len(m.items) > 0 {
			return m.openBucketNamed(m.items[m.list.cursor].name)
		}
	}
	return m, nil
}

func (m bucketsModel) updateCreate(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if handled, discard := m.discard.key(msg.String(), strings.TrimSpace(m.nameInput.Value()) != "" && !m.partialBucketCreated); handled {
		if !discard {
			return m, nil
		}
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	}
	switch msg.String() {
	case "enter":
		if m.partialBucketCreated {
			return m, nil
		}
		name := strings.TrimSpace(m.nameInput.Value())
		if name == "" {
			return m, nil
		}
		m.loading = true
		if err := awsClient.ValidateBucketName(name); err != nil {
			m.loading = false
			m.errs.set(errCreate, plainError(err.Error())) // a message, no details
			return m, nil
		}
		ctx, id := m.mutation.start()
		return m, withTask(id, func() taskResult {
			err := m.client.CreateBucket(ctx, name, m.client.Region)
			if err != nil {
				return bucketErrorMsg{err: err, kind: errCreate}
			}
			return operationDoneMsg{message: fmt.Sprintf("Created bucket %q", name), caps: []capability{capCreateBucket}}
		})
	case "esc":
		m.mode = bucketsList
		if m.partialBucketCreated {
			m.partialBucketCreated = false
			m.loading = true
			cmd := m.init()
			return m, cmd
		}
		return m, nil
	default:
		var cmd tea.Cmd
		m.nameInput, cmd = m.nameInput.Update(msg)
		return m, cmd
	}
}

// --- Detail view updates ---

func (m bucketsModel) updateDetail(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.popup != nil || m.transfer.active() || m.bulkDelete.running {
		return m.updateBrowse(msg)
	}
	if msg.String() == "tab" {
		m.open.tab = (m.open.tab + 1) % 3
		return m, nil
	}
	if msg.String() == "shift+tab" {
		m.open.tab = (m.open.tab + 2) % 3
		return m, nil
	}
	if m.open.tab == tabFiles {
		return m.updateBrowse(msg)
	}
	if msg.String() == "esc" || msg.String() == "left" || msg.String() == "h" {
		return m.leaveBucket()
	}
	if msg.String() == "r" {
		m.open.usersLoading = true
		cmd := tea.Batch(m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
		return m, cmd
	}
	if m.open.tab == tabDetails {
		return m, nil
	}
	return m.updateAccess(msg)
}

// setDetailMessage shows text on the bucket screens' status line. The
// Access tab's note belongs to the line it came with, so it goes too.
func (m *bucketsModel) setDetailMessage(text string) {
	m.detailMessage = text
	m.accessNote, m.accessNoteErr = "", nil
}

func (m bucketsModel) updateDetailConfirm(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirm.handle(msg)
	switch result {
	case confirmAccepted:
		if m.confirm.run == nil {
			m.mode = bucketDetail
			return m, nil
		}
		m.loading = true
		m.mode = bucketDetail
		ctx, id := m.mutation.start()
		action := m.confirm.run
		return m, withTask(id, func() taskResult { return action(ctx) })
	case confirmCancelled:
		m.mode = bucketDetail
	}
	return m, typed
}

// --- File Browser ---

// clearActionDenial clears the notice of an action that just failed with a
// denial when the next key (other than the details key) is pressed on the
// list or Files, Access or Details.
func (m *bucketsModel) clearActionDenial(key string) {
	if (m.mode != bucketsList && m.mode != bucketDetail) || m.inspecting() || m.overlayOpen() || isDetailsKey(key, m.detailsKey()) {
		return
	}
	for _, kind := range mutationErrorKinds {
		if isDenial(m.errs.get(kind)) {
			m.errs.clear(kind)
		}
	}
}

// inspecting reports whether the error details are open.
func (m bucketsModel) inspecting() bool { return m.errView != nil }

// overlayOpen reports whether a popup sits over the screen.
func (m bucketsModel) overlayOpen() bool { return m.popup != nil }
