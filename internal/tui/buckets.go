package tui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atotto/clipboard"
	bubprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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
	bucketDetailAddPrefix                     // typing a new prefix name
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
	filterScope          string
	detailTab            int           // Files, Access, Details
	errs                 []scopedError // most recent last; see errorScope
	failedTransferReview *transferReview
	partialBucketCreated bool
	mutationCancel       context.CancelFunc
	inspectText          string
	errView              *errorDetailsView // the open error details (inspectText is set too)
	inspectTitle         string
	// inspectPath is the raw path the i popup shows, for c to copy;
	// inspectNote says whether it was copied.
	inspectPath, inspectNote string
	browseRequests           *atomic.Uint64
	prefixRequests           *atomic.Uint64
	listRequests             *atomic.Uint64
	userRequests             *atomic.Uint64
	metadataRequests         *atomic.Uint64
	access                   *sessionAccess // shared with App; written only in Update
	checks                   *checker       // eager checks of this session
	focusRequests            *atomic.Uint64 // the latest folder-focus pause
	parentPositions          map[string]browsePosition
	pendingBrowseKey         string
	pendingDelete            []awsClient.BrowseItem
	mutationPending          bool
	cancelling               bool
	quitAfterCancel          bool
	accessOffset             int
	share                    *shareModel
	transferReview           *transferReview
	deleteBucket             bucketItem
	userPickerSource         []userItem
	userPickerFilter         userFilter
	// discard asks before Esc drops a typed bucket, folder or open name.
	discard discardPrompt
	// permFromPicker is set when the permission choice is step 2 of
	// assigning a user picked from the list: Esc goes back to the list.
	permFromPicker   bool
	userPickerOffset int
	dialogOffset     int
	client           *awsClient.Client
	items            []bucketItem
	cursor           int
	offset           int // first visible row for scrolling
	loading          bool
	width            int
	height           int
	mode             bucketsMode
	nameInput        textinput.Model
	confirmField     confirmField // the typed text of the open confirmation
	message          string
	spinner          spinner.Model
	deleteProgress   string // shown during bucket emptying
	deleteRemoved    int64  // objects removed so far by the running bulk delete

	// Detail view fields
	detailCursor   int             // cursor position in detail view (0 = bucket row, 1+ = users, then prefixes)
	prefixes       []prefixItem    // prefixes for currently selected bucket
	policyNote     string          // why the bucket policy state is unknown; empty when known or not loaded
	prefixInput    textinput.Model // for adding new prefixes
	pendingConfirm confirmSpec     // the bucketDetailConfirm confirmation
	confirmAction  string          // description of what will happen
	confirmFunc    func(context.Context) tea.Msg
	detailMessage  string // status message in detail view

	// Bucket user access
	bucketUsers        []bucketUserItem // users with access to current bucket
	bucketUsersLoading bool             // loading users separately
	availableUsers     []userItem       // for the user picker (managed users not yet assigned)
	userPickerCursor   int
	pendingUser        string // user selected in picker, awaiting permission

	// File browser fields
	browsePrefix       string                 // current prefix being browsed (empty = root)
	browseItems        []awsClient.BrowseItem // folders + files at current prefix
	browseCursor       int                    // cursor in browse view
	browseOffset       int                    // scroll offset in browse view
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
	transferSnap  *atomic.Pointer[progress.Snapshot]
	transferBar   bubprogress.Model // bubbles progress bar
	transferLabel string            // e.g. "Uploading photo.jpg"
	// cancelAsk is set while the progress popup asks whether Esc should
	// cancel the transfer.
	cancelAsk        bool
	transferLastDone int64
	transferLastTime time.Time
	transferRate     float64
	transferCancel   context.CancelFunc
	bulkDeleteCancel context.CancelFunc
	bulkDeleting     bool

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
	openRequest   uint64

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
	sp.Style = lipgloss.NewStyle().Foreground(colorPrimary)
	transferBar := bubprogress.New(
		bubprogress.WithDefaultGradient(),
		bubprogress.WithoutPercentage(),
	)
	oi := textinput.New()
	oi.Placeholder = "bucket-name or s3://bucket/path"
	oi.CharLimit = 255
	return bucketsModel{
		client:           client,
		nameInput:        ti,
		confirmField:     newConfirmField(),
		prefixInput:      pi,
		loading:          true,
		spinner:          sp,
		transferBar:      transferBar,
		filterInput:      textinput.New(),
		browseRequests:   &atomic.Uint64{},
		prefixRequests:   &atomic.Uint64{},
		listRequests:     &atomic.Uint64{},
		userRequests:     &atomic.Uint64{},
		metadataRequests: &atomic.Uint64{},
		access:           newSessionAccess(),
		checks:           newChecker(),
		focusRequests:    &atomic.Uint64{},
		knownRegions:     map[string]string{},
		regionRequested:  map[string]bool{},
		openInput:        oi,
	}
}

func (m bucketsModel) init() tea.Cmd {
	m.loading = true
	request := nextRequest(m.listRequests)
	return tea.Batch(m.spinner.Tick, func() tea.Msg {
		ctx := context.Background()
		buckets, err := m.client.ListBuckets(ctx)
		if err != nil {
			return bucketErrorMsg{err: err, kind: "buckets", request: request}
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
	if m.cursor < 0 || m.cursor >= len(m.items) {
		return ""
	}
	return m.items[m.cursor].name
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
			m.errView, m.inspectText, m.inspectTitle = nil, "", ""
		}
		return m, nil
	}
	if key, ok := msg.(tea.KeyMsg); ok && m.inspectText != "" {
		switch key.String() {
		case "esc", "enter", "q":
			m.inspectText, m.inspectTitle, m.inspectPath, m.inspectNote = "", "", "", ""
			m.dialogOffset = 0
		case "c":
			if m.inspectPath != "" {
				m.inspectNote = "Path copied."
				if err := m.copy(m.inspectPath); err != nil {
					m.inspectNote = "Couldn't copy; select the path above."
				}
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
	if key, ok := msg.(tea.KeyMsg); ok && !m.filterActive && !m.userPickerFilter.active && !m.mutationPending {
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
		if msg.String() == "esc" && m.filterScope != "" && !m.ownsInput() {
			m.clearFilter()
			return m, nil
		}
		if msg.String() == "/" && (m.mode == bucketsList || m.mode == bucketDetail && m.detailTab == 0) && !m.ownsInput() {
			cmd := m.beginFilter()
			return m, cmd
		}
		if m.mutationPending {
			if msg.String() == "esc" || msg.String() == "ctrl+c" {
				if m.mutationCancel != nil {
					m.mutationCancel()
				}
				m.cancelling = true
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
		case tea.KeyMsg, urlUploadResolvedMsg, urlUploadResolveFailedMsg, urlUploadProgressTickMsg, spinner.TickMsg, bubprogress.FrameMsg:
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
		if msg.kind == "buckets" && deniedListBuckets(msg.err) {
			// Not an error to show: the list is built from other sources.
			m.listDenied = true
			m.listDeniedErr = msg.err
			m.loading = false
			m.message = ""
			m.clearError("buckets")
			return m, m.refreshFallbackList()
		}
		var forget tea.Cmd
		if msg.kind == "browse" {
			forget = m.forgetIfGone(msg.bucket, msg.prefix, msg.err)
		}
		kind := msg.kind
		if kind == "" {
			kind = "other"
		}
		m.setError(kind, msg.err)
		if msg.kind == "prefixes" && m.cursor >= 0 && m.cursor < len(m.items) {
			m.items[m.cursor].policyKnown = false
			m.policyNote = ""
		}
		if msg.kind == "folder" {
			m.mode = bucketDetailAddFolder
		}
		if msg.kind == "create" {
			var partial *awsClient.PartialBucketCreationError
			m.partialBucketCreated = errors.As(msg.err, &partial)
		}
		if msg.kind == "delete-bucket" {
			m.loading = false
			m.bulkDeleting = false
			m.bulkDeleteCancel = nil
			m.cancelling = false
			m.message = "Bucket deletion stopped. Completed deletions remain. " + m.deleteProgress
			if m.deleteRemoved > 0 && !errors.Is(msg.err, context.Canceled) {
				m.setError("delete-bucket", &stoppedDeleteError{bucket: m.currentBucketName(), removed: m.deleteRemoved, err: msg.err})
			}
			return m, nil
		}
		if msg.kind == "create" {
			m.mode = bucketsCreate
		}
		m.mutationPending = false
		updated, cmd := m.failRun(msg.err)
		return updated, tea.Batch(cmd, forget)

	case bucketsLoadedMsg:
		if !currentRequest(m.listRequests, msg.request) {
			return m, nil
		}
		focused := m.currentBucketName()
		m.listDenied = false
		m.listDeniedErr = nil
		m.listNote = ""
		m.fullBuckets = append([]bucketItem{}, msg.buckets...)
		m.items = msg.buckets
		if m.filterScope == "buckets" {
			m.applyFilter()
		}
		for i, item := range m.items {
			if item.name == focused {
				m.cursor = i
				break
			}
		}
		m.clearError("buckets")
		m.loading = false
		m.message = ""
		m.deleteProgress = ""
		if m.cursor >= len(m.items) {
			m.cursor = max(0, len(m.items)-1)
		}
		// Kick off background stats fetch (CloudWatch) and list checks - list renders immediately
		return m, tea.Batch(m.loadBucketStatsCmd(), m.checkBucketList())

	case bucketDeleteCompleteMsg:
		m.loading = true
		m.bulkDeleting = false
		m.bulkDeleteCancel = nil
		m.cancelling = false
		m.clearError("delete-bucket")
		m.message = msg.message
		m.deleteProgress = ""
		return m, m.init()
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
		m.mutationCancel = nil
		m.clearError(mutationErrorKinds...)
		m.mutationPending = false
		m.cancelling = false
		m.message = msg.message
		m.detailMessage = msg.message
		m.deleteProgress = ""
		m.bulkDeleting = false
		m.bulkDeleteCancel = nil
		// If we were browsing files, reload the current directory
		if m.mode == bucketDetail || m.mode == bucketDetailConfirm || m.browsePrefix != "" || len(m.browseItems) > 0 {
			m.mode = bucketDetail
			m.loading = true
			if m.detailTab == 1 {
				return m, tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
			}
			return m, tea.Batch(m.spinner.Tick, m.loadBrowse())
		}
		// If we're in detail view, reload prefixes and bucket users
		if m.mode == bucketDetail || m.mode == bucketDetailConfirm {
			m.mode = bucketDetail
			if m.cursor < len(m.items) {
				return m, tea.Batch(m.loadPrefixes(), m.loadBucketUsers())
			}
		}
		m.mode = bucketsList
		return m, m.init()

	case deleteProgressMsg:
		m.deleteRemoved = msg.deleted
		m.deleteProgress = fmt.Sprintf("Emptying bucket... %s objects removed", formatWithCommas(msg.deleted))
		return m, nil

	case prefixesLoadedMsg:
		if msg.bucket != m.currentBucketName() || !currentRequest(m.prefixRequests, msg.request) {
			return m, nil
		}
		m.prefixes = msg.prefixes
		m.items[m.cursor].managedPublic = msg.rootPublic
		m.items[m.cursor].managedCustomised = msg.rootCustomised
		m.items[m.cursor].policyKnown = msg.known
		m.policyNote = ""
		if msg.policyErr != nil {
			m.policyNote = policyUnreadableNote(msg.policyErr)
		}
		m.clearError("prefixes")
		return m, nil

	case browseLoadedMsg:
		if msg.bucket != "" && (msg.bucket != m.currentBucketName() || msg.prefix != m.browsePrefix) || !currentRequest(m.browseRequests, msg.request) {
			return m, nil
		}
		focus := m.pendingBrowseKey
		if focus == "" && m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) {
			focus = m.browseItems[m.browseCursor].Key
		}
		selection := m.browseSelected
		// Folders first, each group in listing order.
		sort.SliceStable(msg.items, func(i, j int) bool { return msg.items[i].IsFolder && !msg.items[j].IsFolder })
		m.fullBrowse = append([]awsClient.BrowseItem{}, msg.items...)
		m.browseItems = msg.items
		if m.filterScope == "files" {
			m.applyFilter()
		}
		m.browseSelected = make(map[string]bool)
		for i, item := range m.browseItems {
			if item.Key == focus {
				m.browseCursor = i
			}
			if selection[item.Key] {
				m.browseSelected[item.Key] = true
			}
		}
		m.loading = false
		m.clearError("browse")
		m.pendingBrowseKey = ""
		m.browseCursor, m.browseOffset = viewportBounds(m.browseCursor, m.browseOffset, len(m.browseItems), m.browseVisibleRows())
		bucket := m.currentItem()
		return m, tea.Batch(m.probeFolder(bucket, m.browsePrefix, msg.items), m.rememberOpened(bucket))

	case browseFolderCreatedMsg:
		m.mutationPending = false
		m.mutationCancel = nil
		m.clearError("folder")
		m.clearFilter()
		m.fullBrowse = nil
		m.message = msg.message
		m.detailMessage = msg.message
		m.browsePrefix = msg.prefix
		m.browseItems = nil
		m.browseCursor = 0
		m.browseOffset = 0
		m.mode = bucketDetail
		m.loading = true
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())

	case folderCountedMsg:
		if m.mode != bucketDetail || msg.bucket.name != m.currentBucketName() || msg.prefix != m.browsePrefix || !currentRequest(m.browseRequests, msg.request) {
			return m, nil
		}
		m.loading = false
		m.clearError("folder-count")
		m.folderDeleteBucket = msg.bucket
		m.folderDeleteKey = msg.key
		m.folderDeleteCnt = msg.count
		m.folderDeletePublic = msg.isPublic
		m.folderDeleteKnown = msg.publicKnown
		m.mode = bucketDetailDeleteFolder
		return m, m.confirmField.start()

	case bucketUsersLoadedMsg:
		if msg.bucket != m.currentBucketName() || !currentRequest(m.userRequests, msg.request) {
			return m, nil
		}
		m.setError("users", msg.err)
		if msg.err != nil {
			m.bucketUsers = userPermsToItems(msg.users)
			m.bucketUsersLoading = false
			return m, nil
		}
		m.bucketUsers = userPermsToItems(msg.users)
		m.bucketUsersLoading = false
		return m, nil

	case directBucketMetadataLoadedMsg:
		if m.currentBucketName() != msg.bucket.name || !currentRequest(m.metadataRequests, msg.request) {
			return m, nil
		}
		msg.bucket.policyKnown = m.items[m.cursor].policyKnown
		msg.bucket.managedPublic = m.items[m.cursor].managedPublic
		msg.bucket.managedCustomised = m.items[m.cursor].managedCustomised
		msg.bucket.access = m.items[m.cursor].access
		m.items[m.cursor] = msg.bucket
		return m, nil

	case recentLoadedMsg:
		m.recent = msg.buckets
		return m, m.refreshFallbackList()

	case bucketRegionMsg:
		m.setRegion(msg.name, msg.region)
		if bucket, _ := m.openScope(); bucket == "" {
			return m, m.checkBucketList()
		}
		return m, nil

	case folderFocusMsg:
		return m, m.focusCheck(msg)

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
		m.clearError("picker")
		m.userPickerCursor = 0
		m.userPickerSource = append([]userItem{}, m.availableUsers...)
		m.userPickerFilter = userFilter{}
		m.userPickerOffset = 0
		return m, nil

	case bucketAccessUpdatedMsg:
		m.mutationCancel = nil
		if msg.bucket != m.currentBucketName() {
			return m, nil
		}
		m.setBucketUsers(userPermsToItems(msg.users))
		m.clearError("access", "picker", "users", "other")
		m.detailMessage = msg.message
		m.loading = false
		m.mutationPending = false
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
		m.failedTransferReview = nil
		m.clearError("transfer", "other")
		m.cancelling = false
		m.transferSnap = nil
		m.transferCancel = nil
		m.transferLabel = ""
		m.loading = false
		m.detailMessage = fmt.Sprintf("Downloaded %s to %s", msg.filename, msg.path)
		m.deleteProgress = ""
		return m, nil

	case uploadDoneMsg:
		m.failedTransferReview = nil
		m.clearError("transfer", "other")
		m.cancelling = false
		m.transferSnap = nil
		m.transferCancel = nil
		m.transferLabel = ""
		m.loading = false
		m.detailMessage = fmt.Sprintf("Uploaded %s", msg.filename)
		m.deleteProgress = ""
		// Reload the browse view to show the new file
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())

	case urlUploadDoneMsg:
		if m.urlUpload == nil || msg.ID != 0 && msg.ID != m.urlUpload.id {
			return m, nil
		}
		m.urlUpload = nil
		m.detailMessage = fmt.Sprintf("Uploaded %s (%s)", msg.Key, formatSize(msg.Bytes))
		// Reload the browse view to show the new file
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())

	case urlUploadErrMsg:
		if m.urlUpload == nil || msg.ID != 0 && msg.ID != m.urlUpload.id {
			return m, nil
		}
		if msg.Err.Error() != "cancelled" {
			updated := m.urlUpload.failed(msg.Err)
			m.urlUpload = &updated
			return m, nil
		}
		m.urlUpload = nil
		m.detailMessage = "URL upload cancelled"
		return m, nil

	case spinner.TickMsg:
		if m.loading {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}

	case transferTickMsg:
		if m.transferSnap == nil {
			return m, nil
		}
		snap := m.transferSnap.Load()
		if snap != nil {
			now := time.Now()
			elapsed := now.Sub(m.transferLastTime).Seconds()
			delta := snap.Done - m.transferLastDone
			if elapsed > 0.01 && delta > 0 {
				m.transferRate = float64(delta) / elapsed
			}
			m.transferLastDone = snap.Done
			m.transferLastTime = now
			var barCmd tea.Cmd
			if snap.Total > 0 {
				pct := float64(snap.Done) / float64(snap.Total)
				if pct > 1.0 {
					pct = 1.0
				}
				barCmd = m.transferBar.SetPercent(pct)
			}
			return m, tea.Batch(barCmd, transferTick())
		}
		return m, transferTick()

	case bubprogress.FrameMsg:
		model, cmd := m.transferBar.Update(msg)
		m.transferBar = model.(bubprogress.Model)
		return m, cmd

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
		case bucketDetailAddPrefix:
			return m.updateDetailAddPrefix(msg)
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

// failRun ends the running change, transfer or bulk delete after err.
func (m bucketsModel) failRun(err error) (bucketsModel, tea.Cmd) {
	m.mutationCancel = nil
	m.loading = false
	m.mutationPending = false
	m.cancelling = false
	m.bucketUsersLoading = false
	wasTransfer := m.transferSnap != nil
	if wasTransfer {
		if !errors.Is(err, context.Canceled) && m.failedTransferReview != nil {
			m.transferReview = m.failedTransferReview
			m.transferReview.err = err
		}
		m.transferSnap = nil
		m.transferCancel = nil
		m.transferLabel = ""
	}
	if wasTransfer && errors.Is(err, context.Canceled) {
		m.detailMessage = "Cancelled"
		return m, nil
	}
	if m.bulkDeleting {
		completed := m.deleteProgress
		m.bulkDeleting = false
		m.bulkDeleteCancel = nil
		m.browseSelected = nil
		m.deleteProgress = ""
		m.detailMessage = "Delete stopped. " + completed
		m.clearError("other")
		var stopped error = &annotatedError{prefix: completed + "; ", err: err}
		if m.deleteRemoved > 0 {
			// The popup states the count itself.
			stopped = &stoppedDeleteError{removed: m.deleteRemoved, err: err}
		}
		m.setError("delete", stopped)
		if errors.Is(err, context.Canceled) {
			m.detailMessage = "Delete cancelled. " + completed
			m.clearError("delete")
		}
		m.loading = true
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())
	}
	return m, nil
}

func (m bucketsModel) updateList(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if m.loading && msg.String() != "r" {
		return m, nil
	}
	if cursor, ok := listMove(msg.String(), m.cursor, len(m.items), m.visibleRows(), true); ok {
		m.cursor, m.offset = viewportBounds(cursor, m.offset, len(m.items), m.visibleRows())
		return m, nil
	}
	switch msg.String() {
	case "c":
		m.clearError("create")
		m.mode = bucketsCreate
		m.nameInput.SetValue("")
		m.nameInput.Focus()
		return m, textinput.Blink
	case "o":
		return m.beginOpenByName()
	case "x":
		if len(m.items) > 0 {
			m.clearError("delete-bucket")
			m.mode = bucketsConfirmDeleteNonEmpty
			m.deleteBucket = m.items[m.cursor]
			return m, m.confirmField.start()
		}
	case "r":
		m.loading = true
		return m, m.init()
	case "enter", "right", "l":
		if len(m.items) > 0 {
			return m.openBucketNamed(m.items[m.cursor].name)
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
			m.cursor = i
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
	m.browseCursor = 0
	m.browseOffset = 0
	m.browseSelected = nil
	m.detailCursor = 0
	m.detailMessage = ""
	m.filePanel = nil
	m.resetPrefixState()
	m.clearError(bucketErrorKinds...)
	m.items[m.cursor].policyKnown = false
	m.loading = true
	m.bucketUsers = nil
	m.bucketUsersLoading = true
	return m, tea.Batch(m.spinner.Tick, m.loadBrowse(), m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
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
			m.setError("create", err)
			return m, nil
		}
		m.mutationPending = true
		ctx, cancel := context.WithCancel(context.Background())
		m.mutationCancel = cancel
		return m, func() tea.Msg {
			defer cancel()
			err := m.client.CreateBucket(ctx, name, m.client.Region)
			if err != nil {
				return bucketErrorMsg{err: err, kind: "create"}
			}
			return operationDoneMsg{message: fmt.Sprintf("Created bucket %q", name), caps: []capability{capCreateBucket}}
		}
	case "esc":
		m.mode = bucketsList
		if m.partialBucketCreated {
			m.partialBucketCreated = false
			m.loading = true
			return m, m.init()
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
			bucket = m.items[m.cursor]
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.loading = true
		m.bulkDeleting = true
		m.deleteRemoved = 0
		m.bulkDeleteCancel = cancel
		m.mode = bucketsList
		m.deleteProgress = "Deleting bucket contents... 0 objects removed"
		return m, func() tea.Msg {
			defer cancel()
			err := m.client.EmptyBucket(ctx, bucket.name, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(deleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: "delete-bucket"}
			}
			if err := m.client.DeleteBucket(ctx, bucket.name, bucket.region); err != nil {
				return bucketErrorMsg{err: err, kind: "delete-bucket"}
			}
			return bucketDeleteCompleteMsg{message: fmt.Sprintf("Deleted bucket %s and its contents", bucket.name)}
		}
	case confirmCancelled:
		m.mode = bucketsList
	}
	return m, cmd
}

// --- Detail view updates ---

// cursorSection returns which section the detail cursor is currently in.
func (m bucketsModel) cursorSection() string {
	if m.detailCursor == 0 {
		return "bucket"
	}
	if m.detailCursor <= len(m.bucketUsers) {
		return "users"
	}
	return "prefixes"
}

// setBucketUsers replaces the users with access, keeping the Access cursor
// on the same row: the bucket, the same folder, or the same user. A removed
// user leaves the cursor on the row that took its place.
func (m *bucketsModel) setBucketUsers(users []bucketUserItem) {
	section, user, prefix := m.cursorSection(), m.userIndex(), m.prefixIndex()
	focused := ""
	if section == "users" {
		focused = m.bucketUsers[user].username
	}
	m.bucketUsers = users
	switch section {
	case "prefixes":
		m.detailCursor = 1 + len(users) + prefix
	case "users":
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
	if m.showFilePicker || m.transferSnap != nil || m.bulkDeleting {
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
		return m, tea.Batch(m.loadPrefixes(), m.loadBucketUsers(), m.loadDirectBucketMetadata())
	}
	if m.detailTab == 2 {
		return m, nil
	}
	maxRow := len(m.bucketUsers) + len(m.prefixes)
	switch msg.String() {
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		m.moveAccessCursor(msg.String())
	case "e", "enter":
		if m.cursorSection() == "users" {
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
		m.clearError("picker")
		m.userPickerCursor = 0
		bucket := m.currentBucketName()
		return m, func() tea.Msg {
			users, err := m.client.ListManagedUsers(context.Background())
			if err != nil {
				return bucketErrorMsg{err: err, kind: "picker", bucket: bucket}
			}
			items := make([]userItem, len(users))
			for i, u := range users {
				items[i] = userItem{name: u.Name, keyCount: u.KeyCount, created: u.CreateDate.Format("2006-01-02")}
			}
			return userPickerLoadedMsg{bucket: bucket, items: items}
		}
	case "x":
		if m.cursorSection() == "users" && m.userIndex() >= 0 && m.userIndex() < len(m.bucketUsers) {
			m.mode = bucketDetailConfirmRemoveUser
			return m, m.confirmField.start()
		}
	}
	_, m.accessOffset = viewportBounds(m.detailCursor, m.accessOffset, maxRow+1, m.browseVisibleRows())
	return m, nil
}

func (m bucketsModel) leaveBucket() (bucketsModel, tea.Cmd) {
	nextRequest(m.metadataRequests)
	nextRequest(m.browseRequests)
	nextRequest(m.prefixRequests)
	nextRequest(m.userRequests)
	m.clearFilter()
	m.mode = bucketsList
	m.browsePrefix = ""
	m.browseItems = nil
	m.fullBrowse = nil
	m.browseSelected = nil
	m.detailMessage = ""
	m.resetPrefixState()
	m.clearError(bucketErrorKinds...)
	if m.directBucket {
		return m, tea.Quit
	}
	return m, m.refreshFallbackList()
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
		m.userPickerCursor = 0
		m.userPickerOffset = 0
		return m, nil
	}
	if cursor, ok := listMove(msg.String(), m.userPickerCursor, len(m.availableUsers), m.pickUserRows(), true); ok {
		m.userPickerCursor = cursor
		m.userPickerCursor, m.userPickerOffset = viewportBounds(m.userPickerCursor, m.userPickerOffset, len(m.availableUsers), m.pickUserRows())
		return m, nil
	}
	switch msg.String() {
	case "enter", "right", "l":
		if len(m.availableUsers) > 0 && m.userPickerCursor < len(m.availableUsers) {
			m.pendingUser = m.availableUsers[m.userPickerCursor].name
			m.mode = bucketDetailPickPerm
			m.permFromPicker = true
		}
	case "esc":
		m.mode = bucketDetail
		m.availableUsers = nil
		m.userPickerCursor = 0
	}
	m.userPickerCursor, m.userPickerOffset = viewportBounds(m.userPickerCursor, m.userPickerOffset, len(m.availableUsers), m.pickUserRows())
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
	perms := map[string]model.PermissionLevel{"1": model.PermRead, "2": model.PermReadWrite, "3": model.PermReadWriteDelete}
	perm, ok := perms[msg.String()]
	if !ok {
		return m, nil
	}
	bucket := m.items[m.cursor]
	username := m.pendingUser
	old := "None"
	for _, u := range m.bucketUsers {
		if u.username == username {
			old = string(u.permission)
		}
	}
	m.confirmAction = fmt.Sprintf("Apply access for %s on s3://%s? Current: %s. Requested: %s.", username, bucket.name, old, perm)
	// A new grant needs a review; changing one a user relies on needs yes.
	m.pendingConfirm = confirmSpec{tier: confirm.Review, title: "Grant access", action: "Grant access", lines: []string{clean(m.confirmAction)}}
	if old != "None" {
		m.pendingConfirm = confirmSpec{tier: confirm.TypeYes, title: "Change access", action: "Change access", lines: []string{clean(m.confirmAction)}}
	}
	m.mode = bucketDetailConfirm
	m.permFromPicker = false
	blink := m.confirmField.start()
	m.confirmFunc = func(ctx context.Context) tea.Msg {
		access, err := m.client.GetUserBucketAccess(ctx, username)
		if err != nil {
			return bucketErrorMsg{err: err, kind: "access", bucket: bucket.name}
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
		if err := m.client.SetUserBucketAccess(ctx, username, access); err != nil {
			return bucketErrorMsg{err: err, kind: "access", bucket: bucket.name}
		}
		users, err := m.client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketErrorMsg{err: &annotatedError{prefix: "Access saved; refresh failed: ", err: err}, kind: "access", bucket: bucket.name}
		}
		return bucketAccessUpdatedMsg{bucket: bucket.name, users: users, message: fmt.Sprintf("Applied %s access for %s", perm, username)}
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
			bucket := m.items[m.cursor]
			username := u.username
			m.loading = true
			m.mutationPending = true
			m.mode = bucketDetail

			ctx, cancel := context.WithCancel(context.Background())
			m.mutationCancel = cancel
			return m, func() tea.Msg {
				defer cancel()
				// Get user's full access, remove entry for this bucket
				access, err := m.client.GetUserBucketAccess(ctx, username)
				if err != nil {
					return bucketErrorMsg{err: err, kind: "access"}
				}
				updated := make([]model.BucketAccess, 0, len(access))
				for _, a := range access {
					if a.Bucket != bucket.name {
						updated = append(updated, a)
					}
				}
				err = m.client.SetUserBucketAccess(ctx, username, updated)
				if err != nil {
					return bucketErrorMsg{err: err, kind: "access"}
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
				}
			}
		}
		m.mode = bucketDetail
	default:
		m.mode = bucketDetail
	}
	return m, nil
}

func (m bucketsModel) toggleSelected() (bucketsModel, tea.Cmd) {
	bucket := m.items[m.cursor]
	if !bucket.policyKnown {
		m.setError("access", errors.New("public policy is unknown; refresh Access before editing"))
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
	m.confirmFunc = func(ctx context.Context) tea.Msg {
		var err error
		removed := true
		if current {
			removed, err = m.client.RemovePublicGrant(ctx, bucket.name, prefix, bucket.region)
		} else {
			err = m.client.SetPrefixPublic(ctx, bucket.name, prefix, bucket.region)
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: "access", bucket: bucket.name}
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

func (m bucketsModel) updateDetailAddPrefix(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	if handled, discard := m.discard.key(msg.String(), strings.TrimSpace(m.prefixInput.Value()) != ""); handled {
		if !discard {
			return m, nil
		}
		msg = tea.KeyMsg{Type: tea.KeyEsc}
	}
	switch msg.String() {
	case "enter":
		name := strings.TrimSpace(m.prefixInput.Value())
		if name == "" {
			return m, nil
		}
		// Ensure trailing slash
		if !strings.HasSuffix(name, "/") {
			name += "/"
		}
		// Check for duplicates
		for _, p := range m.prefixes {
			if p.prefix == name {
				m.detailMessage = fmt.Sprintf("Prefix %s already exists", name)
				m.mode = bucketDetail
				return m, nil
			}
		}
		bucket := m.items[m.cursor]
		m.loading = true
		m.mode = bucketDetail
		return m, func() tea.Msg {
			ctx := context.Background()
			err := m.client.CreatePrefix(ctx, bucket.name, name, bucket.region)
			if err != nil {
				return bucketErrorMsg{err: err, kind: "prefix"}
			}
			return operationDoneMsg{message: fmt.Sprintf("Added prefix %s (private by default)", name), bucket: bucket.name, caps: []capability{capNewFolder}}
		}
	case "esc":
		m.mode = bucketDetail
		return m, nil
	default:
		var cmd tea.Cmd
		m.prefixInput, cmd = m.prefixInput.Update(msg)
		return m, cmd
	}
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
				m.detailMessage = fmt.Sprintf("Folder %q already exists here", raw)
				m.mode = bucketDetail
				return m, nil
			}
			if !item.IsFolder && item.Name == raw {
				m.detailMessage = fmt.Sprintf("A file named %q already exists here", raw)
				m.mode = bucketDetail
				return m, nil
			}
		}
		bucket := m.items[m.cursor]
		m.loading = true
		m.mutationPending = true
		m.mode = bucketDetail
		ctx, cancel := context.WithCancel(context.Background())
		m.mutationCancel = cancel
		return m, func() tea.Msg {
			defer cancel()
			err := m.client.CreatePrefix(ctx, bucket.name, newKey, bucket.region)
			if err != nil {
				return bucketErrorMsg{err: err, kind: "folder", bucket: bucket.name}
			}
			return browseFolderCreatedMsg{
				prefix:  newKey,
				message: fmt.Sprintf("Created folder %s", newKey),
			}
		}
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
		m.mutationPending = true
		m.mode = bucketDetail
		ctx, cancel := context.WithCancel(context.Background())
		m.mutationCancel = cancel
		action := m.confirmFunc
		return m, func() tea.Msg { defer cancel(); return action(ctx) }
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
func (m bucketsModel) loadPrefixes() tea.Cmd {
	bucket := m.items[m.cursor]
	request := nextRequest(m.prefixRequests)
	return func() tea.Msg {
		ctx := context.Background()
		prefixNames, err := m.client.ListPrefixes(ctx, bucket.name, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: "prefixes", bucket: bucket.name, request: request}
		}
		accesses, err := m.client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, append([]string{""}, prefixNames...))
		var policyErr error
		if errors.Is(err, awsClient.ErrPolicyUnreadable) {
			// Keep the listing; public state is shown as unknown.
			policyErr, err = err, nil
		}
		if err != nil {
			return bucketErrorMsg{err: err, kind: "prefixes", bucket: bucket.name, request: request}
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

func (m bucketsModel) loadDirectBucketMetadata() tea.Cmd {
	bucket := m.items[m.cursor]
	request := nextRequest(m.metadataRequests)
	return func() tea.Msg {
		ctx := context.Background()
		item := bucket
		msg := directBucketMetadataLoadedMsg{request: request}

		if m.directBucket && item.created == "" {
			buckets, err := m.client.ListBuckets(ctx)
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

		stats, statsErr := m.client.GetBucketStats(ctx, bucket.name, item.region)
		msg.statsErr = statsErr
		item.objects = stats.ObjectCount
		item.sizeBytes = stats.SizeBytes
		item.statsKnown = statsErr == nil && stats.Known
		item.statsUpdated = stats.UpdatedAt
		item.statsChecked = true
		item.statsErr = statsErr

		item.isPublic, item.accessKnown, msg.publicErr = m.client.PublicAccessStatus(ctx, bucket.name, item.region)

		msg.bucket = item
		return msg
	}
}

// loadBucketUsers fetches the list of users with access to the currently selected bucket.
func (m bucketsModel) loadBucketUsers() tea.Cmd {
	bucket := m.items[m.cursor]
	request := nextRequest(m.userRequests)
	return func() tea.Msg {
		ctx := context.Background()
		users, err := m.client.ListBucketUsers(ctx, bucket.name)
		if err != nil {
			return bucketUsersLoadedMsg{bucket: bucket.name, err: err, request: request}
		}
		return bucketUsersLoadedMsg{bucket: bucket.name, users: users, request: request}
	}
}

// progressTickInterval is how often an in-flight transfer or URL upload
// redraws its progress. A var so tests need not wait for it.
var progressTickInterval = 250 * time.Millisecond

// transferTickMsg fires every progressTickInterval while a transfer is in
// flight and drives the progress bar / rate display.
type transferTickMsg struct{}

func transferTick() tea.Cmd {
	return tea.Tick(progressTickInterval, func(time.Time) tea.Msg {
		return transferTickMsg{}
	})
}

// renderTransferProgress returns the multi-line progress block shown
// during an in-flight upload or download. Returns "" when no transfer
// is active.
func (m bucketsModel) renderTransferProgress() string {
	if m.transferSnap == nil {
		return ""
	}
	snap := m.transferSnap.Load()
	if snap == nil {
		return ""
	}

	label := clean(m.transferLabel)
	// A btop-style meter; with an unknown total the meter stays empty.
	fraction := 0.0
	if snap.Total > 0 {
		fraction = float64(snap.Done) / float64(snap.Total)
	}
	bar := meterBar(fraction, min(48, popupInner(popupSmall, m.width)-2))

	done := formatSize(snap.Done)
	rate := progress.FormatRate(m.transferRate)

	var status string
	if snap.Total > 0 {
		total := formatSize(snap.Total)
		pct := float64(snap.Done) / float64(snap.Total) * 100
		eta := ""
		if rateVal := progress.ParseRateBytesPerSec(rate); rateVal > 0 {
			remaining := float64(snap.Total-snap.Done) / rateVal
			eta = " - ETA " + progress.FormatDuration(time.Duration(remaining*float64(time.Second)))
		}
		status = fmt.Sprintf("%s / %s (%.0f%%) - %s%s", done, total, pct, rate, eta)
	} else {
		status = fmt.Sprintf("%s - %s", done, rate)
	}

	return fmt.Sprintf("  %s\n  %s\n  %s\n", label, bar, dimStyle.Render(status))
}

// --- File Browser ---

func (m bucketsModel) loadBrowse() tea.Cmd {
	bucket := m.items[m.cursor]
	prefix := m.browsePrefix
	request := nextRequest(m.browseRequests)
	return func() tea.Msg {
		ctx := context.Background()
		items, err := m.client.ListContents(ctx, bucket.name, prefix, bucket.region)
		if err != nil {
			return bucketErrorMsg{err: err, kind: "browse", bucket: bucket.name, prefix: prefix, request: request}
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
		if m.transferCancel != nil {
			m.transferCancel()
			m.cancelling = true
		}
		return m, nil
	}
	if m.bulkDeleting {
		if msg.String() == "esc" && m.bulkDeleteCancel != nil {
			m.bulkDeleteCancel()
		}
		return m, nil
	}

	switch msg.String() {
	case "i":
		if m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) {
			m.inspectTitle = "Full path"
			m.inspectPath = "s3://" + m.currentBucketName() + "/" + m.browseItems[m.browseCursor].Key
			m.inspectText = "Full object path\n" + clean(m.inspectPath)
			m.inspectNote = ""
			m.dialogOffset = 0
		}
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		rows := m.browseVisibleRows()
		cursor, _ := listMove(msg.String(), m.browseCursor, len(m.browseItems), rows, true)
		m.browseCursor, m.browseOffset = viewportBounds(cursor, m.browseOffset, len(m.browseItems), rows)
		return m, m.scheduleFocusCheck()
	case "enter", "right", "l":
		if m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) && m.browseItems[m.browseCursor].IsFolder {
			if m.parentPositions == nil {
				m.parentPositions = make(map[string]browsePosition)
			}
			m.parentPositions[m.browsePrefix] = browsePosition{key: m.browseItems[m.browseCursor].Key, filter: m.filterInput.Value(), cursor: m.browseCursor, offset: m.browseOffset}
			prefix := m.browseItems[m.browseCursor].Key
			m.clearFilter()
			m.clearError(filesMutationKinds...)
			m.browsePrefix = prefix
			m.browseSelected = nil
			m.browseItems = nil
			m.fullBrowse = nil
			m.browseCursor = 0
			m.browseOffset = 0
			m.loading = true
			return m, tea.Batch(m.spinner.Tick, m.loadBrowse())
		}
		if m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) && msg.String() == "enter" {
			item := m.browseItems[m.browseCursor]
			m.filePanel = &item
			m.filePanelNote = ""
		}
	case "left", "h", "esc":
		if m.transferSnap != nil && m.transferCancel != nil {
			m.transferCancel()
			m.cancelling = true
			return m, nil
		}
		if msg.String() == "esc" && len(m.browseSelected) > 0 {
			// Esc clears the selection before it leaves the folder.
			m.browseSelected = nil
			return m, nil
		}
		if m.browsePrefix == "" {
			return m.leaveBucket()
		}
		m.clearFilter()
		m.clearError(filesMutationKinds...)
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
		m.browseCursor = position.cursor
		m.browseOffset = position.offset
		if position.filter != "" {
			m.filterScope = "files"
			m.filterInput.SetValue(position.filter)
		}
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())
	case " ":
		if m.browseCursor < len(m.browseItems) {
			if m.browseSelected == nil {
				m.browseSelected = make(map[string]bool)
			}
			key := m.browseItems[m.browseCursor].Key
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
		if m.browseCursor < len(m.browseItems) {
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
			item := m.browseItems[m.browseCursor]
			bucket := m.items[m.cursor]
			if item.IsFolder {
				// Folder delete - count objects first (with spinner)
				m.loading = true
				m.deleteProgress = "Counting objects..."
				request := nextRequest(m.browseRequests)
				prefix := m.browsePrefix
				return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
					ctx := context.Background()
					count, err := m.client.CountObjects(ctx, bucket.name, item.Key, bucket.region)
					if err != nil {
						return bucketErrorMsg{err: err, kind: "folder-count", bucket: bucket.name, prefix: prefix, request: request}
					}
					accesses, err := m.client.GetPrefixAccessStatus(ctx, bucket.name, bucket.region, []string{item.Key})
					if err != nil && !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: "folder-count", bucket: bucket.name, prefix: prefix, request: request}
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
			m.confirmFunc = func(ctx context.Context) tea.Msg {
				err := m.client.DeleteObject(ctx, bucket.name, item.Key, bucket.region)
				if err != nil {
					return bucketErrorMsg{err: err, kind: "delete"}
				}
				return operationDoneMsg{message: fmt.Sprintf("Deleted %s", item.Name), bucket: bucket.name, prefix: prefix, caps: []capability{capDelete}}
			}
			m.mode = bucketDetailConfirm
			return m, m.confirmField.start()
		}
	case "d":
		if m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) && !m.browseItems[m.browseCursor].IsFolder {
			return m.prepareDownload(m.browseItems[m.browseCursor])
		}
	case "s":
		if m.browseCursor >= 0 && m.browseCursor < len(m.browseItems) && !m.browseItems[m.browseCursor].IsFolder {
			bucket := m.items[m.cursor]
			share := newShare(m.client, bucket.name, m.browseItems[m.browseCursor].Key, bucket.region)
			if st, _, _ := m.access.State(bucket.name, m.browsePrefix, capDownload); st == stateDenied {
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
		return m, tea.Batch(m.spinner.Tick, m.loadBrowse())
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
	bucket := m.items[m.cursor]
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
		parts = append(parts, fmt.Sprintf("%d file%s", files, pluralSuffix(files)))
	}
	if folders > 0 {
		parts = append(parts, fmt.Sprintf("%d folder%s", folders, pluralSuffix(folders)))
	}
	return strings.Join(parts, " and ")
}

func pluralSuffix(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func (m bucketsModel) updateDeleteSelection(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	result, typed := m.confirmSpec().handle(&m.confirmField, msg)
	switch result {
	case confirmAccepted:

		if m.cursor < 0 || m.cursor >= len(m.items) {
			m.mode = bucketDetail
			m.detailMessage = "Delete cancelled: bucket is no longer available"
			return m, nil
		}
		bucket := m.items[m.cursor]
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
			m.detailMessage = "Delete cancelled: selection is no longer available"
			return m, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.loading = true
		m.mode = bucketDetail
		m.deleteProgress = "Deleting selected items..."
		m.bulkDeleting = true
		m.deleteRemoved = 0
		m.bulkDeleteCancel = cancel
		return m, func() tea.Msg {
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
				return bucketErrorMsg{err: err, kind: "delete"}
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
								return bucketErrorMsg{err: &annotatedError{err: err, suffix: "; " + publicGrantCheckWarning}, kind: "delete"}
							}
							return bucketErrorMsg{err: errors.Join(err, &annotatedError{prefix: "public-access cleanup also failed: ", err: cleanupErr}), kind: "delete"}
						}
					}
					return bucketErrorMsg{err: err, kind: "delete"}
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
						return bucketErrorMsg{err: err, kind: "delete"}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		}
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
			m.detailMessage = "Delete cancelled: the original bucket is no longer selected."
			return m, nil
		}
		m.loading = true
		m.deleteProgress = "Deleting folder... 0 objects removed"
		m.mode = bucketDetail
		folderKey := m.folderDeleteKey
		ctx, cancel := context.WithCancel(context.Background())
		m.bulkDeleting = true
		m.deleteRemoved = 0
		m.bulkDeleteCancel = cancel
		return m, func() tea.Msg {
			defer cancel()
			err := m.client.DeletePrefix(ctx, bucket.name, folderKey, bucket.region, func(deleted int64) {
				if prog != nil {
					prog.Send(folderDeleteProgressMsg{deleted: deleted})
				}
			})
			if err != nil {
				return bucketErrorMsg{err: err, kind: "delete"}
			}
			message := fmt.Sprintf("Deleted folder %s and all its contents", folderKey)
			// When the grant state is unknown, still try the cleanup in case the policy became readable.
			if m.folderDeletePublic || !m.folderDeleteKnown {
				err = m.client.SetPrefixPrivate(ctx, bucket.name, folderKey, bucket.region)
				if err != nil {
					if !errors.Is(err, awsClient.ErrPolicyUnreadable) {
						return bucketErrorMsg{err: err, kind: "delete"}
					}
					message += "; " + publicGrantCheckWarning
				}
			}
			return operationDoneMsg{message: message, bucket: bucket.name, caps: []capability{capDelete}}
		}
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
	if (m.mode != bucketsList && m.mode != bucketDetail) || m.inspectText != "" || m.overlayOpen() || isDetailsKey(key, m.detailsKey()) {
		return
	}
	for _, kind := range mutationErrorKinds {
		if isDenial(m.errorFor(kind)) {
			m.clearError(kind)
		}
	}
}

// overlayOpen reports whether a panel or dialog sits over the screen.
func (m bucketsModel) overlayOpen() bool {
	return m.filePanel != nil || m.uploadChooser || m.transferReview != nil || m.share != nil || m.urlUpload != nil || m.showFilePicker
}
