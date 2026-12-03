package tui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	bubprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/progress"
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

type prefixItem struct {
	prefix   string
	isPublic bool
	// customised: the folder's s3m grant is public but was edited outside s3m.
	customised bool
}

func prefixItemFor(a model.PrefixAccess) prefixItem {
	return prefixItem{prefix: a.Prefix, isPublic: a.IsPublic, customised: a.Customised}
}

type bucketsMode int

const (
	bucketsList                   bucketsMode = iota
	bucketsCreate                             // typing a new bucket name
	bucketsConfirmDeleteNonEmpty              // type the bucket name to delete it and its contents
	bucketDetail                              // viewing a single bucket's details
	bucketDetailAddFolder                     // typing a new folder name while browsing inside a prefix
	bucketDetailConfirm                       // confirm pendingConfirm (file delete, access or public change)
	bucketDetailDeleteFolder                  // type the folder name to delete it
	bucketDetailDeleteSelection               // type "delete N items" to delete the selection
	bucketDetailPickUser                      // selecting a user to add
	bucketDetailPickPerm                      // choosing permission level for new user
	bucketDetailConfirmRemoveUser             // type yes to remove a user's access
	bucketsOpenByName                         // typing a bucket name to open
)

type bucketUserItem struct {
	username   string
	permission model.PermissionLevel
}

type bucketsModel struct {
	fullBuckets          []bucketItem
	fullBrowse           []awsClient.BrowseItem
	filterInput          textinput.Model
	filterActive         bool
	filterScope          filterScope
	detailTab            int      // Files, Access, Details
	errs                 errorSet // see errorScope
	failedTransferReview *transferReview
	partialBucketCreated bool
	errView              *errorDetailsView // the open error details
	// inspectPath is the raw path the i popup shows, for c to copy, and
	// is set only while it is open; inspectNote says whether it was copied.
	inspectPath, inspectNote string
	// The latest read of each kind; older results are dropped.
	listLoad, browseLoad, prefixLoad, usersLoad, metadataLoad latest
	access                                                    *sessionAccess // shared with App; written only in Update
	checks                                                    *checker       // eager checks of this session
	focusPause                                                latest         // the latest folder-focus pause
	filterPause                                               latest         // the latest bucket-filter pause
	parentPositions                                           map[string]browsePosition
	pendingBrowseKey                                          string
	pendingDelete                                             []awsClient.BrowseItem
	// The changes on their way: a single change, a transfer, a bulk delete.
	mutation, transfer, bulkDelete task
	quitAfterCancel                bool
	share                          *shareModel
	transferReview                 *transferReview
	deleteBucket                   bucketItem
	userPickerSource               []userItem
	userPickerFilter               userFilter
	// discard asks before Esc drops a typed bucket, folder or open name.
	discard discardPrompt
	// permFromPicker is set when the permission choice is step 2 of
	// assigning a user picked from the list: Esc goes back to the list.
	permFromPicker bool
	dialogOffset   int
	client         *awsClient.Client
	items          []bucketItem
	list           listState // the bucket list; its cursor is also the open bucket
	loading        bool
	width          int
	height         int
	mode           bucketsMode
	nameInput      textinput.Model
	confirmField   confirmField // the typed text of the open confirmation
	message        string
	spinner        spinner.Model
	deleteProgress string // shown during bucket emptying
	deleteRemoved  int64  // objects removed so far by the running bulk delete

	// Detail view fields
	detailCursor   int             // cursor position in detail view (0 = bucket row, 1+ = users, then prefixes)
	prefixes       []prefixItem    // prefixes for currently selected bucket
	policyNote     string          // why the bucket policy state is unknown; empty when known or not loaded
	prefixInput    textinput.Model // for adding new prefixes
	pendingConfirm confirmSpec     // the bucketDetailConfirm confirmation
	confirmAction  string          // description of what will happen
	confirmFunc    func(context.Context) taskResult
	detailMessage  string // status message in detail view
	accessNote     string // boxed note on Access: the self-read note of the last edit
	// accessNoteErr is the users reload failure that followed the save the
	// note belongs to: only its notice carries the note.
	accessNoteErr error

	// Bucket user access
	bucketUsers        []bucketUserItem // users with access to current bucket
	bucketUsersLoading bool             // loading users separately
	availableUsers     []userItem       // for the user picker (managed users not yet assigned)
	userPicker         listState
	pendingUser        string // user selected in picker, awaiting permission

	// File browser fields
	browsePrefix       string                 // current prefix being browsed (empty = root)
	browseItems        []awsClient.BrowseItem // folders + files at current prefix
	browse             listState              // cursor and scroll in browse view
	browseSelected     map[string]bool        // selected keys in the current browse listing
	folderDeleteKey    string                 // key of folder being deleted
	folderDeleteBucket bucketItem             // bucket captured when the folder count began
	folderDeleteCnt    int64                  // object count for folder delete confirm
	folderDeletePublic bool                   // whether the folder being deleted also has public access
	folderDeleteKnown  bool                   // whether folderDeletePublic was read from the bucket policy

	// File picker fields
	filePicker     filePickerModel
	showFilePicker bool

	// URL upload sub-model (non-nil while active)
	urlUpload *urlUploadModel

	// directBucket is true when the app was launched with --bucket, so the
	// bucket list is unreachable and esc from the detail view should quit.
	directBucket bool

	// Transfer progress (upload via p, download via g).
	// transferSnap is non-nil while a transfer is in flight.
	transferSnap  *progressFeed
	transferLabel string // e.g. "Uploading photo.jpg"
	transferMeter rateMeter
	// cancelAsk is set while the progress popup asks whether Esc should
	// cancel the transfer.
	cancelAsk bool

	// filePanel is the file Enter opened, shown in a small panel.
	filePanel     *awsClient.BrowseItem
	filePanelNote string
	copyText      func(string) error // clipboard writer; nil uses the system clipboard
	// uploadChooser is the u dialog; uploadChoice 0 is local, 1 is URL.
	uploadChooser bool
	uploadChoice  int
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
		confirmField:    newConfirmField(),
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

func (m bucketsModel) currentBucketName() string {
	if m.list.cursor < 0 || m.list.cursor >= len(m.items) {
		return ""
	}
	return m.items[m.list.cursor].name
}

func userPermsToItems(users []model.UserPermission) []bucketUserItem {
	items := make([]bucketUserItem, len(users))
	for i, u := range users {
		items[i] = bucketUserItem{username: u.Username, permission: u.Permission}
	}
	return items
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
	if key, ok := msg.(tea.KeyMsg); ok && m.inspectPath != "" {
		switch key.String() {
		case "esc", "enter", "q":
			m.inspectPath, m.inspectNote = "", ""
			m.dialogOffset = 0
		case "c":
			m.inspectNote = "Path copied."
			if err := m.copy(m.inspectPath); err != nil {
				m.inspectNote = "Couldn't copy; select the path above."
			}
		case "up", "k", "pgup":
			m.dialogOffset = max(0, m.dialogOffset-1)
		case "down", "j", "pgdown":
			m.dialogOffset++
		}
		return m, nil
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.filePanel != nil {
		return m.updateFilePanel(key)
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.uploadChooser {
		return m.updateUploadChooser(key)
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
	if key, ok := msg.(tea.KeyMsg); ok && (m.mode != bucketsList && m.mode != bucketDetail && m.mode != bucketDetailPickUser || m.mode == bucketDetail && m.detailTab == 2) {
		if key.String() == "pgdown" {
			m.dialogOffset += max(1, m.height-6)
			return m, nil
		}
		if key.String() == "pgup" {
			m.dialogOffset = max(0, m.dialogOffset-max(1, m.height-6))
			return m, nil
		}
	}
	if result, ok := msg.(transferCheckedMsg); ok {
		return m.updateTransferChecked(result)
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.transferReview != nil {
		return m.updateTransferReview(key)
	}
	if m.share != nil {
		switch msg.(type) {
		case tea.KeyMsg, sharePreparedMsg, shareGeneratedMsg:
			updated, cmd := m.share.Update(msg)
			m.share = &updated
			return m, cmd
		case shareClosedMsg:
			m.share = nil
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
		if msg.String() == "/" && (m.mode == bucketsList || m.mode == bucketDetail && m.detailTab == 0) && !m.ownsInput() {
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
	// Delegate all messages to the URL upload sub-model while it is active.
	// urlUploadDoneMsg / urlUploadErrMsg fall through so the cases below can
	// clean up m.urlUpload and refresh the browse listing.
	if m.urlUpload != nil {
		switch msg.(type) {
		case urlUploadDoneMsg, urlUploadErrMsg:
			// handled below - fall through
		case tea.KeyMsg, urlUploadResolvedMsg, urlUploadResolveFailedMsg, transferTickMsg, spinner.TickMsg, bubprogress.FrameMsg:
			updated, cmd := m.urlUpload.Update(msg)
			m.urlUpload = &updated
			return m, cmd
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
		if msg.kind == errPrefixes && m.list.cursor >= 0 && m.list.cursor < len(m.items) {
			m.items[m.list.cursor].policyKnown = false
			m.policyNote = ""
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
			m.message = "Bucket deletion stopped. Completed deletions remain. " + m.deleteProgress
			if m.deleteRemoved > 0 && !errors.Is(msg.err, context.Canceled) {
				// The bucket the delete was started for, carried in its
				// error: r may have reloaded the list and moved the cursor.
				name := msg.bucket
				if name == "" {
					name = m.deleteBucket.name
				}
				m.errs.set(errDeleteBucket, &stoppedDeleteError{bucket: name, removed: m.deleteRemoved, err: msg.err})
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
		focused := m.currentBucketName()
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
		m.deleteProgress = ""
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
		m.deleteProgress = ""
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
		m.deleteProgress = ""
		m.bulkDelete.finish()
		// If we were browsing files, reload the current directory
		if m.mode == bucketDetail || m.mode == bucketDetailConfirm || m.browsePrefix != "" || len(m.browseItems) > 0 {
			m.mode = bucketDetail
			m.loading = true
			if m.detailTab == 1 {
				cmd := tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
				return m, cmd
			}
			cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
			return m, cmd
		}
		// If we're in detail view, reload prefixes and bucket users
		if m.mode == bucketDetail || m.mode == bucketDetailConfirm {
			m.mode = bucketDetail
			if m.list.cursor < len(m.items) {
				cmd := tea.Batch(m.loadPrefixes(), m.loadBucketUsers())
				return m, cmd
			}
		}
		m.mode = bucketsList
		cmd := m.init()
		return m, cmd

	case deleteProgressMsg:
		m.deleteRemoved = msg.deleted
		m.deleteProgress = fmt.Sprintf("Emptying bucket... %s objects removed", formatWithCommas(msg.deleted))
		return m, nil

	case prefixesLoadedMsg:
		if msg.bucket != m.currentBucketName() || !m.prefixLoad.current(msg.request) {
			return m, nil
		}
		m.prefixes = msg.prefixes
		m.items[m.list.cursor].managedPublic = msg.rootPublic
		m.items[m.list.cursor].managedCustomised = msg.rootCustomised
		m.items[m.list.cursor].policyKnown = msg.known
		m.policyNote = ""
		if msg.policyErr != nil {
			m.policyNote = policyUnreadableNote(msg.policyErr)
		}
		m.errs.clear(errPrefixes)
		return m, nil

	case browseLoadedMsg:
		if msg.bucket != "" && (msg.bucket != m.currentBucketName() || msg.prefix != m.browsePrefix) || !m.browseLoad.current(msg.request) {
			return m, nil
		}
		focus := m.pendingBrowseKey
		if focus == "" && m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) {
			focus = m.browseItems[m.browse.cursor].Key
		}
		selection := m.browseSelected
		// Folders first, each group in listing order.
		sort.SliceStable(msg.items, func(i, j int) bool { return msg.items[i].IsFolder && !msg.items[j].IsFolder })
		m.fullBrowse = append([]awsClient.BrowseItem{}, msg.items...)
		m.browseItems = msg.items
		if m.filterScope == filterFiles {
			m.applyFilter()
		}
		m.browseSelected = make(map[string]bool)
		for i, item := range m.browseItems {
			if item.Key == focus {
				m.browse.cursor = i
			}
			if selection[item.Key] {
				m.browseSelected[item.Key] = true
			}
		}
		m.loading = false
		m.errs.clear(errBrowse)
		m.pendingBrowseKey = ""
		m.browse.clamp(len(m.browseItems), m.browseVisibleRows())
		bucket := m.currentItem()
		cmd := tea.Batch(m.probeFolder(bucket, m.browsePrefix, msg.items), m.rememberOpened(bucket))
		return m, cmd

	case browseFolderCreatedMsg:
		if !m.mutation.current(msg.task) {
			return m, nil
		}
		m.mutation.finish()
		m.errs.clear(errFolder)
		m.clearFilter()
		m.fullBrowse = nil
		m.message = msg.message
		m.setDetailMessage(msg.message)
		m.browsePrefix = msg.prefix
		m.browseItems = nil
		m.browse = listState{}
		m.mode = bucketDetail
		m.loading = true
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case folderCountedMsg:
		if m.mode != bucketDetail || msg.bucket.name != m.currentBucketName() || msg.prefix != m.browsePrefix || !m.browseLoad.current(msg.request) {
			return m, nil
		}
		m.loading = false
		m.errs.clear(errFolderCount)
		m.folderDeleteBucket = msg.bucket
		m.folderDeleteKey = msg.key
		m.folderDeleteCnt = msg.count
		m.folderDeletePublic = msg.isPublic
		m.folderDeleteKnown = msg.publicKnown
		m.mode = bucketDetailDeleteFolder
		return m, m.confirmField.start()

	case bucketUsersLoadedMsg:
		if msg.bucket != m.currentBucketName() || !m.usersLoad.current(msg.request) {
			return m, nil
		}
		m.errs.set(errUsers, msg.err)
		m.bucketUsers = userPermsToItems(msg.users)
		m.bucketUsersLoading = false
		return m, nil

	case directBucketMetadataLoadedMsg:
		if m.currentBucketName() != msg.bucket.name || !m.metadataLoad.current(msg.request) {
			return m, nil
		}
		msg.bucket.policyKnown = m.items[m.list.cursor].policyKnown
		msg.bucket.managedPublic = m.items[m.list.cursor].managedPublic
		msg.bucket.managedCustomised = m.items[m.list.cursor].managedCustomised
		msg.bucket.access = m.items[m.list.cursor].access
		m.items[m.list.cursor] = msg.bucket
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

	case folderFocusMsg:
		return m, m.focusCheck(msg)

	case filterPauseMsg:
		if !m.filterPause.current(msg.id) || m.mode != bucketsList {
			return m, nil
		}
		return m, m.checkBucketList()

	case bucketOpenResolvedMsg:
		return m.openResolved(msg)

	case userPickerLoadedMsg:
		if msg.bucket != m.currentBucketName() || m.mode != bucketDetailPickUser {
			return m, nil
		}
		// Filter out users already assigned to this bucket
		assigned := make(map[string]bool, len(m.bucketUsers))
		for _, u := range m.bucketUsers {
			assigned[u.username] = true
		}
		m.availableUsers = nil
		for _, u := range msg.items {
			if !assigned[u.name] {
				m.availableUsers = append(m.availableUsers, u)
			}
		}
		m.loading = false
		m.errs.clear(errPicker)
		m.userPicker = listState{}
		m.userPickerSource = append([]userItem{}, m.availableUsers...)
		m.userPickerFilter = userFilter{}
		return m, nil

	case bucketAccessUpdatedMsg:
		if !m.mutation.current(msg.task) {
			return m, nil
		}
		m.mutation.finish()
		if msg.bucket != m.currentBucketName() {
			return m, nil
		}
		m.setBucketUsers(userPermsToItems(msg.users))
		m.errs.clear(errAccess, errPicker, errUsers, errOther)
		m.setDetailMessage(msg.message)
		m.accessNote, m.accessNoteErr = msg.note, nil
		m.loading = false
		return m, nil

	case folderDeleteProgressMsg:
		m.deleteRemoved = msg.deleted
		m.deleteProgress = fmt.Sprintf("Deleting folder... %s objects removed", formatWithCommas(msg.deleted))
		return m, nil

	case selectionDeleteProgressMsg:
		m.deleteRemoved = msg.deleted
		m.deleteProgress = fmt.Sprintf("Deleting selected items... %s objects removed", formatWithCommas(msg.deleted))
		return m, nil

	case downloadDoneMsg:
		if !m.transfer.current(msg.task) {
			return m, nil
		}
		m.failedTransferReview = nil
		m.errs.clear(errTransfer, errOther)
		m.transfer.finish()
		m.transferSnap = nil
		m.transferLabel = ""
		m.loading = false
		m.setDetailMessage(fmt.Sprintf("Downloaded %s to %s", msg.filename, msg.path))
		m.deleteProgress = ""
		return m, nil

	case uploadDoneMsg:
		if !m.transfer.current(msg.task) {
			return m, nil
		}
		m.failedTransferReview = nil
		m.errs.clear(errTransfer, errOther)
		m.transfer.finish()
		m.transferSnap = nil
		m.transferLabel = ""
		m.loading = false
		m.setDetailMessage(fmt.Sprintf("Uploaded %s", msg.filename))
		m.deleteProgress = ""
		// Reload the browse view to show the new file
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case urlUploadDoneMsg:
		if m.urlUpload == nil || msg.ID != m.urlUpload.id {
			return m, nil
		}
		m.urlUpload = nil
		m.setDetailMessage(fmt.Sprintf("Uploaded %s (%s)", msg.Key, progress.FormatBytes(msg.Bytes)))
		// Reload the browse view to show the new file
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case urlUploadErrMsg:
		if m.urlUpload == nil || msg.ID != m.urlUpload.id {
			return m, nil
		}
		if !errors.Is(msg.Err, errURLUploadCancelled) {
			updated := m.urlUpload.failed(msg.Err)
			m.urlUpload = &updated
			return m, nil
		}
		m.urlUpload = nil
		m.setDetailMessage("URL upload cancelled")
		return m, nil

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}

	case transferTickMsg:
		if m.transferSnap == nil || !m.transfer.current(msg.id) {
			return m, nil
		}
		if snap := m.transferSnap.load(); snap != nil {
			m.transferMeter.observe(snap.done, time.Now())
		}
		return m, transferTick(msg.id)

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
		case bucketDetailConfirm:
			return m.updateDetailConfirm(msg)
		case bucketDetailDeleteFolder:
			return m.updateDeleteFolder(msg)
		case bucketDetailDeleteSelection:
			return m.updateDeleteSelection(msg)
		case bucketDetailPickUser:
			return m.updateBucketDetailPickUser(msg)
		case bucketDetailPickPerm:
			return m.updateBucketDetailPickPerm(msg)
		case bucketDetailConfirmRemoveUser:
			return m.updateBucketDetailConfirmRemoveUser(msg)
		case bucketsOpenByName:
			return m.updateOpenByName(msg)
		}
	}
	return m, nil
}

// busy reports whether a change, transfer, bulk delete or URL upload is on
// its way.
func (m bucketsModel) busy() bool {
	return m.mutation.running || m.transfer.running || m.bulkDelete.running || m.urlUpload != nil && m.urlUpload.Active()
}

// cancel asks everything on its way to stop.
func (m *bucketsModel) cancel() tea.Cmd {
	m.mutation.requestCancel()
	m.transfer.requestCancel()
	m.bulkDelete.requestCancel()
	if m.urlUpload != nil {
		updated, cmd := m.urlUpload.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		m.urlUpload = &updated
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
	m.bucketUsersLoading = false
	wasTransfer := m.transfer.current(id)
	if wasTransfer {
		if !errors.Is(err, context.Canceled) && m.failedTransferReview != nil {
			m.transferReview = m.failedTransferReview
			m.transferReview.err = err
		}
		m.transferSnap = nil
		m.transfer.finish()
		m.transferLabel = ""
	}
	if wasTransfer && errors.Is(err, context.Canceled) {
		m.errs.clear(errTransfer)
		m.setDetailMessage("Cancelled")
		return m, nil
	}
	if m.bulkDelete.current(id) {
		completed := m.deleteProgress
		m.bulkDelete.finish()
		m.browseSelected = nil
		m.deleteProgress = ""
		m.setDetailMessage("Delete stopped. " + completed)
		m.errs.clear(errOther)
		var stopped error = &annotatedError{prefix: completed + "; ", err: err}
		if m.deleteRemoved > 0 {
			// The popup states the count itself.
			stopped = &stoppedDeleteError{removed: m.deleteRemoved, err: err}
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
			m.mode = bucketsConfirmDeleteNonEmpty
			m.deleteBucket = m.items[m.list.cursor]
			return m, m.confirmField.start()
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

// openBucketNamed opens the named bucket from the list on its Files tab.
func (m bucketsModel) openBucketNamed(name string) (bucketsModel, tea.Cmd) {
	m.clearFilter()
	found := false
	for i, item := range m.items {
		if item.name == name {
			m.list.cursor = i
			found = true
			break
		}
	}
	if !found {
		return m, nil
	}
	m.mode = bucketDetail
	m.detailTab = 0
	m.browsePrefix = ""
	m.browseItems = nil
	m.fullBrowse = nil
	m.browse = listState{}
	m.browseSelected = nil
	m.detailCursor = 0
	m.setDetailMessage("")
	m.filePanel = nil
	m.resetPrefixState()
	m.errs.clear(bucketErrorKinds...)
	m.items[m.list.cursor].policyKnown = false
	m.loading = true
	m.bucketUsers = nil
	m.bucketUsersLoading = true
	cmd := tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
	return m, cmd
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

func (m bucketsModel) updateConfirmDeleteNonEmpty(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, cmd := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmAccepted:
		bucket := m.deleteBucket
		if bucket.name == "" {
			bucket = m.items[m.list.cursor]
			m.deleteBucket = bucket
		}
		ctx, id := m.bulkDelete.start()
		m.loading = true
		m.deleteRemoved = 0
		m.mode = bucketsList
		m.deleteProgress = "Deleting bucket contents... 0 objects removed"
		return m, withTask(id, func() taskResult {
			err := m.client.EmptyBucket(ctx, bucket.name, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(deleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDeleteBucket, bucket: bucket.name}
			}
			if err := m.client.DeleteBucket(ctx, bucket.name, bucket.region); err != nil {
				return bucketErrorMsg{err: err, kind: errDeleteBucket, bucket: bucket.name}
			}
			return bucketDeleteCompleteMsg{message: fmt.Sprintf("Deleted bucket %s and its contents", bucket.name)}
		})
	case confirmCancelled:
		m.mode = bucketsList
	}
	return m, cmd
}

// --- Detail view updates ---

// accessSection is a part of the Access tab's list.
type accessSection string

const (
	sectionBucket   accessSection = "bucket"   // the bucket's public access row
	sectionUsers    accessSection = "users"    // the managed users with access
	sectionPrefixes accessSection = "prefixes" // the folders
)

// cursorSection is the part of the Access list the cursor is in.
// cursorRowKind is the kind of Access row under the cursor.
func (m bucketsModel) cursorRowKind() rowKind {
	if m.cursorSection() == sectionUsers {
		return userRow
	}
	return policyRow
}

func (m bucketsModel) cursorSection() accessSection {
	if m.detailCursor == 0 {
		return sectionBucket
	}
	if m.detailCursor <= len(m.bucketUsers) {
		return sectionUsers
	}
	return sectionPrefixes
}

// setBucketUsers replaces the users with access, keeping the Access cursor
// on the same row: the bucket, the same folder, or the same user. A removed
// user leaves the cursor on the row that took its place.
func (m *bucketsModel) setBucketUsers(users []bucketUserItem) {
	section, user, prefix := m.cursorSection(), m.userIndex(), m.prefixIndex()
	focused := ""
	if section == sectionUsers {
		focused = m.bucketUsers[user].username
	}
	m.bucketUsers = users
	switch section {
	case sectionPrefixes:
		m.detailCursor = 1 + len(users) + prefix
	case sectionUsers:
		m.detailCursor = min(m.detailCursor, len(users))
		for i, u := range users {
			if u.username == focused {
				m.detailCursor = 1 + i
			}
		}
	}
}

// userIndex returns the index into bucketUsers for the current cursor position.
func (m bucketsModel) userIndex() int {
	return m.detailCursor - 1
}

// prefixIndex returns the index into prefixes for the current cursor position.
func (m bucketsModel) prefixIndex() int {
	return m.detailCursor - 1 - len(m.bucketUsers)
}

func (m bucketsModel) updateDetail(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.showFilePicker || m.transferSnap != nil || m.bulkDelete.running {
		return m.updateBrowse(msg)
	}
	if msg.String() == "tab" {
		m.detailTab = (m.detailTab + 1) % 3
		return m, nil
	}
	if msg.String() == "shift+tab" {
		m.detailTab = (m.detailTab + 2) % 3
		return m, nil
	}
	if m.detailTab == 0 {
		return m.updateBrowse(msg)
	}
	if msg.String() == "esc" || msg.String() == "left" || msg.String() == "h" {
		return m.leaveBucket()
	}
	if msg.String() == "r" {
		m.bucketUsersLoading = true
		cmd := tea.Batch(m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
		return m, cmd
	}
	if m.detailTab == 2 {
		return m, nil
	}
	switch msg.String() {
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		m.moveAccessCursor(msg.String())
	case "e", "enter":
		if m.cursorSection() == sectionUsers {
			idx := m.userIndex()
			if idx >= 0 && idx < len(m.bucketUsers) {
				m.pendingUser = m.bucketUsers[idx].username
				m.permFromPicker = false
				m.mode = bucketDetailPickPerm
			}
		} else {
			return m.toggleSelected()
		}
	case "a":
		if m.bucketUsersLoading {
			return m, nil
		}
		m.mode = bucketDetailPickUser
		m.loading = true
		m.errs.clear(errPicker)
		m.userPicker.cursor = 0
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
		if m.cursorSection() == sectionUsers && m.userIndex() >= 0 && m.userIndex() < len(m.bucketUsers) {
			m.mode = bucketDetailConfirmRemoveUser
			return m, m.confirmField.start()
		}
	}
	return m, nil
}

// setDetailMessage shows text on the bucket screens' status line. The
// Access tab's note belongs to the line it came with, so it goes too.
func (m *bucketsModel) setDetailMessage(text string) {
	m.detailMessage = text
	m.accessNote, m.accessNoteErr = "", nil
}

func (m bucketsModel) leaveBucket() (bucketsModel, tea.Cmd) {
	// Results still on their way belong to the bucket being left.
	m.metadataLoad.next()
	m.browseLoad.next()
	m.prefixLoad.next()
	m.usersLoad.next()
	m.clearFilter()
	m.mode = bucketsList
	m.browsePrefix = ""
	m.browseItems = nil
	m.fullBrowse = nil
	m.browseSelected = nil
	m.setDetailMessage("")
	m.resetPrefixState()
	m.errs.clear(bucketErrorKinds...)
	if m.directBucket {
		return m, tea.Quit
	}
	cmd := m.refreshFallbackList()
	// The list may now show rows no check has reached yet.
	return m, tea.Batch(cmd, m.checkBucketList())
}

func (m bucketsModel) updateBucketDetailPickUser(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.userPickerSource == nil {
		m.userPickerSource = append([]userItem{}, m.availableUsers...)
	}
	if msg.String() == "esc" && !m.userPickerFilter.active && m.userPickerFilter.query != "" {
		m.userPickerFilter.active = true
	}
	if m.userPickerFilter.key(msg) {
		m.availableUsers = nil
		for _, item := range m.userPickerSource {
			if m.userPickerFilter.matches(item.name) {
				m.availableUsers = append(m.availableUsers, item)
			}
		}
		m.userPicker = listState{}
		return m, nil
	}
	if m.userPicker.move(msg.String(), len(m.availableUsers), m.pickUserRows()) {
		return m, nil
	}
	switch msg.String() {
	case "enter", "right", "l":
		if len(m.availableUsers) > 0 && m.userPicker.cursor < len(m.availableUsers) {
			m.pendingUser = m.availableUsers[m.userPicker.cursor].name
			m.mode = bucketDetailPickPerm
			m.permFromPicker = true
		}
	case "esc":
		m.mode = bucketDetail
		m.availableUsers = nil
		m.userPicker.cursor = 0
	}
	m.userPicker.clamp(len(m.availableUsers), m.pickUserRows())
	return m, nil
}

func (m bucketsModel) updateBucketDetailPickPerm(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if msg.String() == "esc" {
		// Step 2 of assigning goes back to the list; an edit closes.
		m.mode = bucketDetail
		if m.permFromPicker {
			m.mode = bucketDetailPickUser
		}
		m.permFromPicker = false
		m.pendingUser = ""
		return m, nil
	}
	perm, ok := permissionKey(msg.String())
	if !ok {
		return m, nil
	}
	bucket := m.items[m.list.cursor]
	username := m.pendingUser
	old := model.PermissionLevel("")
	for _, u := range m.bucketUsers {
		if u.username == username {
			old = u.permission
		}
	}
	m.confirmAction = fmt.Sprintf("Apply access for %s on s3://%s? Current: %s. Requested: %s.", username, bucket.name, permissionLabel(old), permissionLabel(perm))
	// The rows and level names of the Bucket access review.
	lines := kvBlock([]kv{{"User", clean(username)}, {"Bucket", clean(bucket.name)}, {"Current", permissionLabel(old)}, {"Requested", permissionLabel(perm)}}, popupInner(popupSmall, m.width))
	// A new grant needs a review; changing one a user relies on needs yes.
	m.pendingConfirm = confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: lines}
	if old != "" {
		m.pendingConfirm = confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: lines}
	}
	m.mode = bucketDetailConfirm
	m.permFromPicker = false
	blink := m.confirmField.start()
	m.confirmFunc = func(ctx context.Context) taskResult {
		access, err := m.client.GetUserBucketAccess(ctx, username)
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
		written, err := m.client.SetUserBucketAccessReport(ctx, username, access)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess, bucket: bucket.name}
		}
		note := ""
		if written.SelfReadOmitted {
			note = selfReadNote(username)
		}
		users, err := m.client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketErrorMsg{err: &annotatedError{prefix: "Access saved; refresh failed: ", err: err}, kind: errAccess, bucket: bucket.name, note: note}
		}
		return bucketAccessUpdatedMsg{bucket: bucket.name, users: users, message: fmt.Sprintf("Applied %s access for %s", perm, username), note: note}
	}
	return m, blink
}

func (m bucketsModel) updateBucketDetailConfirmRemoveUser(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmOpen:
		return m, typed
	case confirmAccepted:
		idx := m.userIndex()
		if idx >= 0 && idx < len(m.bucketUsers) {
			u := m.bucketUsers[idx]
			bucket := m.items[m.list.cursor]
			username := u.username
			m.loading = true
			m.mode = bucketDetail
			ctx, id := m.mutation.start()
			return m, withTask(id, func() taskResult {
				// Get user's full access, remove entry for this bucket
				access, err := m.client.GetUserBucketAccess(ctx, username)
				if err != nil {
					return bucketErrorMsg{err: err, kind: errAccess}
				}
				updated := make([]model.BucketAccess, 0, len(access))
				for _, a := range access {
					if a.Bucket != bucket.name {
						updated = append(updated, a)
					}
				}
				written, err := m.client.SetUserBucketAccessReport(ctx, username, updated)
				if err != nil {
					return bucketErrorMsg{err: err, kind: errAccess}
				}
				note := ""
				if written.SelfReadOmitted {
					note = selfReadNote(username)
				}
				users := make([]model.UserPermission, 0, len(m.bucketUsers)-1)
				for _, item := range m.bucketUsers {
					if item.username == username {
						continue
					}
					users = append(users, model.UserPermission{Username: item.username, Permission: item.permission})
				}
				return bucketAccessUpdatedMsg{
					bucket:  bucket.name,
					message: fmt.Sprintf("Removed %s access to %s", username, bucket.name),
					users:   users,
					note:    note,
				}
			})
		}
		m.mode = bucketDetail
	default:
		m.mode = bucketDetail
	}
	return m, nil
}

func (m bucketsModel) toggleSelected() (bucketsModel, tea.Cmd) {
	bucket := m.items[m.list.cursor]
	if !bucket.policyKnown {
		m.errs.set(errAccess, errors.New("public policy is unknown; refresh Access before editing"))
		return m, nil
	}
	prefix := ""
	current := bucket.managedPublic
	if m.detailCursor > len(m.bucketUsers) {
		idx := m.prefixIndex()
		if idx < 0 || idx >= len(m.prefixes) {
			return m, nil
		}
		prefix = m.prefixes[idx].prefix
		current = m.prefixes[idx].isPublic
	}
	action, title := "Add managed public read grant", "Make public"
	if current {
		action, title = "Remove managed public read grant", "Make private"
	}
	m.confirmAction = fmt.Sprintf("%s for s3://%s/%s? This changes the bucket policy and public settings. Other grants may still apply.", action, bucket.name, prefix)
	m.confirmFunc = func(ctx context.Context) taskResult {
		var err error
		removed := true
		if current {
			removed, err = m.client.RemovePublicGrant(ctx, bucket.name, prefix, bucket.region)
		} else {
			err = m.client.SetPrefixPublic(ctx, bucket.name, prefix, bucket.region)
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: errAccess, bucket: bucket.name}
		}
		if !removed {
			return operationDoneMsg{message: fmt.Sprintf("No s3m public grant existed for s3://%s/%s; nothing changed.", bucket.name, prefix), bucket: bucket.name}
		}
		return operationDoneMsg{message: "Applied public access change. Refresh Access to inspect current settings.", bucket: bucket.name, caps: []capability{capChangePublic}}
	}
	m.pendingConfirm = confirmSpec{tier: confirm.TypeYes, title: title, action: title, lines: []string{clean(m.confirmAction)}}
	m.mode = bucketDetailConfirm
	return m, m.confirmField.start()
}

func (m bucketsModel) updateBrowseAddFolder(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if handled, discard := m.discard.key(msg.String(), strings.TrimSpace(m.prefixInput.Value()) != ""); handled {
		if !discard {
			return m, nil
		}
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	}
	switch msg.String() {
	case "enter":
		raw := strings.TrimSpace(m.prefixInput.Value())
		raw = strings.Trim(raw, "/")
		if raw == "" {
			return m, nil
		}
		newKey := m.browsePrefix + raw + "/"
		// Reject duplicates within the current view
		entries := m.fullBrowse
		if entries == nil {
			entries = m.browseItems
		}
		for _, item := range entries {
			if item.Key == newKey {
				m.setDetailMessage(fmt.Sprintf("Folder %q already exists here", raw))
				m.mode = bucketDetail
				return m, nil
			}
			if !item.IsFolder && item.Name == raw {
				m.setDetailMessage(fmt.Sprintf("A file named %q already exists here", raw))
				m.mode = bucketDetail
				return m, nil
			}
		}
		bucket := m.items[m.list.cursor]
		m.loading = true
		m.mode = bucketDetail
		ctx, id := m.mutation.start()
		return m, withTask(id, func() taskResult {
			err := m.client.CreatePrefix(ctx, bucket.name, newKey, bucket.region)
			if err != nil {
				return bucketErrorMsg{err: err, kind: errFolder, bucket: bucket.name}
			}
			return browseFolderCreatedMsg{
				prefix:  newKey,
				message: fmt.Sprintf("Created folder %s", newKey),
			}
		})
	case "esc":
		m.mode = bucketDetail
		return m, nil
	default:
		var cmd tea.Cmd
		m.prefixInput, cmd = m.prefixInput.Update(msg)
		return m, cmd
	}
}

func (m bucketsModel) updateDetailConfirm(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmAccepted:
		if m.confirmFunc == nil {
			m.mode = bucketDetail
			return m, nil
		}
		m.loading = true
		m.mode = bucketDetail
		ctx, id := m.mutation.start()
		action := m.confirmFunc
		return m, withTask(id, func() taskResult { return action(ctx) })
	case confirmCancelled:
		m.mode = bucketDetail
	}
	return m, typed
}

// publicGrantCheckWarning is appended to a successful delete when the
// post-delete grant cleanup could not read the bucket policy.
const publicGrantCheckWarning = "could not check public grants (bucket policy not readable)"

// resetPrefixState forgets the previous bucket's prefixes so a failed load
// never shows them for another bucket.
func (m *bucketsModel) resetPrefixState() {
	m.prefixes = nil
	m.policyNote = ""
}

// loadPrefixes fetches prefix list and access status for the currently selected bucket.
func (m *bucketsModel) loadPrefixes() tea.Cmd {
	bucket := m.items[m.list.cursor]
	request, client := m.prefixLoad.next(), m.client
	return func() tea.Msg {
		ctx := context.Background()
		prefixNames, err := client.ListPrefixes(ctx, bucket.name, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errPrefixes, bucket: bucket.name, request: request}
		}
		accesses, err := client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, append([]string{""}, prefixNames...))
		var policyErr error
		if errors.Is(err, awsClient.ErrPolicyUnreadable) {
			// Keep the listing; public state is shown as unknown.
			policyErr, err = err, nil
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: errPrefixes, bucket: bucket.name, request: request}
		}
		items := make([]prefixItem, 0, len(prefixNames))
		var root prefixItem
		for _, a := range accesses {
			if a.Prefix == "" {
				root = prefixItemFor(a)
				continue
			}
			items = append(items, prefixItemFor(a))
		}
		return prefixesLoadedMsg{bucket: bucket.name, prefixes: items, request: request, rootPublic: root.isPublic, rootCustomised: root.customised, known: policyErr == nil, policyErr: policyErr}
	}
}

func (m *bucketsModel) loadDirectBucketMetadata() tea.Cmd {
	bucket := m.items[m.list.cursor]
	request, client, direct := m.metadataLoad.next(), m.client, m.directBucket
	return func() tea.Msg {
		ctx := context.Background()
		item := bucket
		msg := directBucketMetadataLoadedMsg{request: request}

		if direct && item.created == "" {
			buckets, err := client.ListBuckets(ctx)
			msg.listErr = err
			for _, b := range buckets {
				if b.Name != bucket.name {
					continue
				}
				item.region = b.Region
				item.created = b.CreationDate.Format("2006-01-02")
				break
			}
		}

		stats, statsErr := client.GetBucketStats(ctx, bucket.name, item.region)
		msg.statsErr = statsErr
		item.objects = stats.ObjectCount
		item.sizeBytes = stats.SizeBytes
		item.statsKnown = statsErr == nil && stats.Known
		item.statsUpdated = stats.UpdatedAt
		item.statsChecked = true
		item.statsErr = statsErr

		item.isPublic, item.accessKnown, msg.publicErr = client.PublicAccessStatus(ctx, bucket.name, item.region)

		msg.bucket = item
		return msg
	}
}

// loadBucketUsers fetches the list of users with access to the currently selected bucket.
func (m *bucketsModel) loadBucketUsers() tea.Cmd {
	bucket := m.items[m.list.cursor]
	request, client := m.usersLoad.next(), m.client
	return func() tea.Msg {
		ctx := context.Background()
		users, err := client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketUsersLoadedMsg{bucket: bucket.name, err: err, request: request}
		}
		return bucketUsersLoadedMsg{bucket: bucket.name, users: users, request: request}
	}
}

// renderTransferProgress returns the multi-line progress block shown
// during an in-flight upload or download. Returns "" when no transfer
// is active.
func (m bucketsModel) renderTransferProgress() string {
	if m.transferSnap == nil {
		return ""
	}
	snap := m.transferSnap.load()
	if snap == nil {
		return ""
	}

	label := clean(m.transferLabel)
	// A btop-style meter; with an unknown total the meter stays empty.
	fraction := 0.0
	if snap.total > 0 {
		fraction = float64(snap.done) / float64(snap.total)
	}
	bar := meterBar(fraction, min(48, popupInner(popupSmall, m.width)-2))

	// Amounts and pace on two lines, so each fits the small popup at any
	// realistic size; the meter shows the percentage.
	amounts, pace := m.transferMeter.amounts(*snap, false), m.transferMeter.pace(*snap)

	return fmt.Sprintf("  %s\n  %s\n  %s\n  %s\n", label, bar, dimStyle.Render(amounts), dimStyle.Render(pace))
}

// --- File Browser ---

func (m *bucketsModel) loadBrowse() tea.Cmd {
	bucket := m.items[m.list.cursor]
	prefix := m.browsePrefix
	request, client := m.browseLoad.next(), m.client
	return func() tea.Msg {
		ctx := context.Background()
		items, err := client.ListContents(ctx, bucket.name, prefix, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: errBrowse, bucket: bucket.name, prefix: prefix, request: request}
		}
		return browseLoadedMsg{items: items, bucket: bucket.name, prefix: prefix, request: request}
	}
}

func (m bucketsModel) updateBrowse(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	// When the file picker is active, delegate all keys to it
	if m.showFilePicker {
		ownedInput := m.filePicker.ownsInput()
		fp, cmd, selected := m.filePicker.update(msg)
		m.filePicker = fp
		m.filePicker.width = m.width
		m.filePicker.height = m.height
		if msg.String() == "esc" && !ownedInput {
			m.showFilePicker = false
			return m, nil
		}
		if selected != "" {
			m.showFilePicker = false
			return m.prepareLocalUpload(selected)
		}
		return m, cmd
	}

	if m.transferSnap != nil {
		// Esc asks first; y cancels. Ctrl+C cancels at once.
		switch {
		case m.cancelAsk:
			m.cancelAsk = false
			if msg.String() != "y" && msg.String() != "Y" {
				return m, nil
			}
		case msg.String() == "esc":
			m.cancelAsk = true
			return m, nil
		case msg.String() != "ctrl+c":
			return m, nil
		}
		m.transfer.requestCancel()
		return m, nil
	}
	if m.bulkDelete.running {
		// Esc stops the delete; the status keeps its progress.
		if msg.String() == "esc" {
			m.bulkDelete.stop()
		}
		return m, nil
	}

	switch msg.String() {
	case "i":
		if m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) {
			m.inspectPath = "s3://" + m.currentBucketName() + "/" + m.browseItems[m.browse.cursor].Key
			m.inspectNote = ""
			m.dialogOffset = 0
		}
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		rows := m.browseVisibleRows()
		m.browse.move(msg.String(), len(m.browseItems), rows)
		cmd := m.scheduleFocusCheck()
		return m, cmd
	case "enter", "right", "l":
		if m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) && m.browseItems[m.browse.cursor].IsFolder {
			if m.parentPositions == nil {
				m.parentPositions = make(map[string]browsePosition)
			}
			m.parentPositions[m.browsePrefix] = browsePosition{key: m.browseItems[m.browse.cursor].Key, filter: m.filterInput.Value(), list: m.browse}
			prefix := m.browseItems[m.browse.cursor].Key
			m.clearFilter()
			m.errs.clear(filesMutationKinds...)
			m.browsePrefix = prefix
			m.browseSelected = nil
			m.browseItems = nil
			m.fullBrowse = nil
			m.browse = listState{}
			m.loading = true
			cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
			return m, cmd
		}
		if m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) && msg.String() == "enter" {
			item := m.browseItems[m.browse.cursor]
			m.filePanel = &item
			m.filePanelNote = ""
		}
	case "left", "h", "esc":
		if msg.String() == "esc" && len(m.browseSelected) > 0 {
			// Esc clears the selection before it leaves the folder.
			m.browseSelected = nil
			return m, nil
		}
		if m.browsePrefix == "" {
			return m.leaveBucket()
		}
		m.clearFilter()
		m.errs.clear(filesMutationKinds...)
		m.browseSelected = nil
		trimmed := strings.TrimSuffix(m.browsePrefix, "/")
		parent := ""
		if slash := strings.LastIndex(trimmed, "/"); slash >= 0 {
			parent = trimmed[:slash+1]
		}
		m.browsePrefix = parent
		m.browseItems = nil
		m.fullBrowse = nil
		m.loading = true
		position := m.parentPositions[parent]
		m.pendingBrowseKey = position.key
		m.browse = position.list
		if position.filter != "" {
			m.filterScope = filterFiles
			m.filterInput.SetValue(position.filter)
		}
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd
	case " ":
		if m.browse.cursor < len(m.browseItems) {
			if m.browseSelected == nil {
				m.browseSelected = make(map[string]bool)
			}
			key := m.browseItems[m.browse.cursor].Key
			if m.browseSelected[key] {
				delete(m.browseSelected, key)
			} else {
				m.browseSelected[key] = true
			}
		}
	case "a":
		if len(m.browseSelected) > 0 {
			m.browseSelected = nil
		} else {
			m.browseSelected = make(map[string]bool, len(m.browseItems))
			for _, item := range m.browseItems {
				m.browseSelected[item.Key] = true
			}
		}
	case "x":
		if m.browse.cursor < len(m.browseItems) {
			if len(m.browseSelected) > 0 {
				files, folders := m.selectedBrowseCounts()
				m.confirmAction = fmt.Sprintf("Delete %s?", describeBrowseSelection(files, folders))
				m.pendingDelete = nil
				for _, item := range m.browseItems {
					if m.browseSelected[item.Key] {
						m.pendingDelete = append(m.pendingDelete, item)
					}
				}
				m.mode = bucketDetailDeleteSelection
				return m, m.confirmField.start()
			}
			item := m.browseItems[m.browse.cursor]
			bucket := m.items[m.list.cursor]
			if item.IsFolder {
				// Folder delete - count objects first (with spinner)
				m.loading = true
				m.deleteProgress = "Counting objects..."
				request := m.browseLoad.next()
				prefix := m.browsePrefix
				return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
					ctx := context.Background()
					count, err := m.client.CountObjects(ctx, bucket.name, item.Key, bucket.region)
					if err != nil {
						return bucketErrorMsg{err: err, kind: errFolderCount, bucket: bucket.name, prefix: prefix, request: request}
					}
					accesses, err := m.client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, []string{item.Key})
					if err != nil && !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: errFolderCount, bucket: bucket.name, prefix: prefix, request: request}
					}
					// An unreadable policy leaves the public state unknown; deletion may still proceed.
					known := err == nil && len(accesses) > 0 && accesses[0].Known
					isPublic := known && accesses[0].IsPublic
					return folderCountedMsg{bucket: bucket, prefix: prefix, request: request, name: item.Name, key: item.Key, count: count, isPublic: isPublic, publicKnown: known}
				})
			}
			// File delete
			prefix := m.browsePrefix
			m.confirmAction = "Delete " + clean("s3://"+bucket.name+"/"+item.Key) + "?"
			m.pendingConfirm = confirmSpec{tier: confirm.TypeName, title: "Delete file", action: "Delete", want: item.Name,
				lines: []string{m.confirmAction, "This cannot be undone."}}
			m.confirmFunc = func(ctx context.Context) taskResult {
				err := m.client.DeleteObject(ctx, bucket.name, item.Key, bucket.region)
				if err != nil {
					return bucketErrorMsg{err: err, kind: errDelete}
				}
				return operationDoneMsg{message: fmt.Sprintf("Deleted %s", item.Name), bucket: bucket.name, prefix: prefix, caps: []capability{capDelete}}
			}
			m.mode = bucketDetailConfirm
			return m, m.confirmField.start()
		}
	case "d":
		if m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) && !m.browseItems[m.browse.cursor].IsFolder {
			return m.prepareDownload(m.browseItems[m.browse.cursor])
		}
	case "s":
		if m.browse.cursor >= 0 && m.browse.cursor < len(m.browseItems) && !m.browseItems[m.browse.cursor].IsFolder {
			bucket := m.items[m.list.cursor]
			share := newShare(m.client, bucket.name, m.browseItems[m.browse.cursor].Key, bucket.region)
			if m.access.lookup(bucket.name, m.browsePrefix, capDownload).state == stateDenied {
				share.downloadDenied = true
			}
			m.share = &share
			return m, m.share.Init()
		}
	case "n":
		// Create a new folder at the current browse prefix
		m.mode = bucketDetailAddFolder
		m.prefixInput.SetValue("")
		m.prefixInput.Focus()
		return m, textinput.Blink
	case "u":
		m.uploadChooser = true
		m.uploadChoice = 0
		return m, nil
	case "r":
		m.loading = true
		m.access.forgetProbe(m.currentBucketName(), m.browsePrefix)
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd
	}
	return m, nil
}

// openLocalUpload opens the local file picker for an upload.
func (m bucketsModel) openLocalUpload() (bucketsModel, tea.Cmd) {
	fp := newFilePicker()
	fp.width = m.width
	fp.height = m.height
	fp = fp.loadDir()
	m.filePicker = fp
	m.showFilePicker = true
	return m, nil
}

// openURLUpload opens the upload-from-URL flow.
func (m bucketsModel) openURLUpload() (bucketsModel, tea.Cmd) {
	bucket := m.items[m.list.cursor]
	um := newURLUpload(m.client, bucket.name, bucket.region, m.browsePrefix)
	um.width = m.width
	m.urlUpload = &um
	return m, m.urlUpload.Init()
}

// updateUploadChooser handles the u dialog: From this computer or From a URL.
func (m bucketsModel) updateUploadChooser(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	switch msg.String() {
	case "tab", "shift+tab":
		m.uploadChoice = 1 - m.uploadChoice
	case "up", "k", "down", "j", "home", "end", "pgup", "pgdown":
		m.uploadChoice, _ = listMove(msg.String(), m.uploadChoice, 2, 1, true)
	case "enter", "right", "l":
		m.uploadChooser = false
		if m.uploadChoice == 1 {
			return m.openURLUpload()
		}
		return m.openLocalUpload()
	case "esc", "left", "h":
		m.uploadChooser = false
	}
	return m, nil
}

// updateFilePanel handles keys in the panel Enter opens on a file.
func (m bucketsModel) updateFilePanel(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	item := *m.filePanel
	switch msg.String() {
	case "esc", "left", "q":
		m.filePanel = nil
	case "d", "s", "x":
		m.filePanel = nil
		return m.updateBrowse(msg)
	case "i":
		path := "s3://" + m.currentBucketName() + "/" + item.Key
		if err := m.copy(path); err != nil {
			m.filePanelNote = "Couldn't copy; the full path is shown above."
		} else {
			m.filePanelNote = "Path copied."
		}
	}
	return m, nil
}

// copy writes text to the clipboard (m.copyText in tests).
func (m bucketsModel) copy(text string) error {
	copyText := m.copyText
	if copyText == nil {
		copyText = clipboard.WriteAll
	}
	return copyText(text)
}

func (m bucketsModel) selectedBrowseCounts() (files, folders int) {
	for _, item := range m.browseItems {
		if !m.browseSelected[item.Key] {
			continue
		}
		if item.IsFolder {
			folders++
		} else {
			files++
		}
	}
	return files, folders
}

func describeBrowseSelection(files, folders int) string {
	parts := make([]string, 0, 2)
	if files > 0 {
		parts = append(parts, plural(files, "file"))
	}
	if folders > 0 {
		parts = append(parts, plural(folders, "folder"))
	}
	return strings.Join(parts, " and ")
}

func (m bucketsModel) updateDeleteSelection(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmAccepted:

		if m.list.cursor < 0 || m.list.cursor >= len(m.items) {
			m.mode = bucketDetail
			m.setDetailMessage("Delete cancelled: bucket is no longer available")
			return m, nil
		}
		bucket := m.items[m.list.cursor]
		selected := append([]awsClient.BrowseItem{}, m.pendingDelete...)
		if m.pendingDelete == nil {
			for _, item := range m.browseItems {
				if m.browseSelected[item.Key] {
					selected = append(selected, item)
				}
			}
		}
		if len(selected) == 0 {
			m.mode = bucketDetail
			m.browseSelected = nil
			m.setDetailMessage("Delete cancelled: selection is no longer available")
			return m, nil
		}
		ctx, id := m.bulkDelete.start()
		m.loading = true
		m.mode = bucketDetail
		m.deleteProgress = "Deleting selected items..."
		m.deleteRemoved = 0
		return m, withTask(id, func() taskResult {
			var deleted int64
			fileKeys := make([]string, 0, len(selected))
			folderKeys := make([]string, 0, len(selected))
			for _, item := range selected {
				if item.IsFolder {
					folderKeys = append(folderKeys, item.Key)
				} else {
					fileKeys = append(fileKeys, item.Key)
				}
			}
			fileDeleted, err := m.client.DeleteObjectKeys(ctx, bucket.name, fileKeys, bucket.region, func(count int64) {
				if prog != nil {
					prog.Send(selectionDeleteProgressMsg{deleted: count})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDelete}
			}
			deleted = fileDeleted
			deletedFolders := make([]string, 0, len(folderKeys))
			for _, folderKey := range folderKeys {
				before := deleted
				if err := m.client.DeletePrefix(ctx, bucket.name, folderKey, bucket.region, func(folderDeleted int64) {
					deleted = before + folderDeleted
					if prog != nil {
						prog.Send(selectionDeleteProgressMsg{deleted: deleted})
					}
				}); err != nil {
					if len(deletedFolders) > 0 {
						cleanupCtx := context.WithoutCancel(ctx)
						if cleanupErr := m.client.SetPrefixesPrivate(cleanupCtx, bucket.name, deletedFolders, bucket.region); cleanupErr != nil {
							if errors.Is(cleanupErr, awsClient.ErrPolicyUnreadable) {
								return bucketErrorMsg{err: &annotatedError{err: err, suffix: "; " + publicGrantCheckWarning}, kind: errDelete}
							}
							return bucketErrorMsg{err: errors.Join(err, &annotatedError{prefix: "public-access cleanup also failed: ", err: cleanupErr}), kind: errDelete}
						}
					}
					return bucketErrorMsg{err: err, kind: errDelete}
				}
				deletedFolders = append(deletedFolders, folderKey)
			}
			message := fmt.Sprintf(
				"Deleted %s objects across %s selected items",
				formatWithCommas(deleted), formatWithCommas(int64(len(selected))),
			)
			if len(deletedFolders) > 0 {
				if err := m.client.SetPrefixesPrivate(ctx, bucket.name, deletedFolders, bucket.region); err != nil {
					if !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: errDelete}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		})
	case confirmCancelled:
		m.mode = bucketDetail
	}
	return m, typed
}

func (m bucketsModel) updateDeleteFolder(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmAccepted:
		bucket := m.folderDeleteBucket
		if bucket.name == "" || bucket.name != m.currentBucketName() {
			m.mode = bucketDetail
			m.setDetailMessage("Delete cancelled: the original bucket is no longer selected.")
			return m, nil
		}
		m.loading = true
		m.deleteProgress = "Deleting folder... 0 objects removed"
		m.mode = bucketDetail
		folderKey := m.folderDeleteKey
		ctx, id := m.bulkDelete.start()
		m.deleteRemoved = 0
		return m, withTask(id, func() taskResult {
			err := m.client.DeletePrefix(ctx, bucket.name, folderKey, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(folderDeleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: errDelete}
			}
			message := fmt.Sprintf("Deleted folder %s and all its contents", folderKey)
			// When the grant state is unknown, still try the cleanup in case the policy became readable.
			if m.folderDeletePublic || !m.folderDeleteKnown {
				err = m.client.SetPrefixPrivate(ctx, bucket.name, folderKey, bucket.region)
				if err != nil {
					if !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: errDelete}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		})
	case confirmCancelled:
		m.deleteProgress = ""
		m.folderDeletePublic = false
		m.folderDeleteKnown = false
		m.mode = bucketDetail
	}
	return m, typed
}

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

// inspecting reports whether the error details or the path popup is open.
func (m bucketsModel) inspecting() bool { return m.errView != nil || m.inspectPath != "" }

// overlayOpen reports whether a panel or dialog sits over the screen.
func (m bucketsModel) overlayOpen() bool {
	return m.filePanel != nil || m.uploadChooser || m.transferReview != nil || m.share != nil || m.urlUpload != nil || m.showFilePicker
}
