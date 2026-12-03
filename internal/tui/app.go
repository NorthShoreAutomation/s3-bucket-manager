package tui

import (
	"context"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/buildinfo"
	"github.com/dcorbell/s3m/internal/model"
	"github.com/dcorbell/s3m/internal/safetext"
)

type screen int

const (
	screenBuckets screen = iota
	screenBucketDetail
	screenUsers
	screenUserDetail
	screenCreateBucket
	screenCreateUser
	screenCredentials
)

// App is the root Bubble Tea model.
type App struct {
	client     *awsClient.Client
	screen     screen
	width      int
	height     int
	buckets    bucketsModel
	users      usersModel
	quitPrompt bool
	commands   *commandsPanel
	// access is the session access record, shared with the sub-models by
	// pointer and written only in Update.
	access *sessionAccess
	// session counts profile switches; command results carry it.
	session uint64
	// profiles is the p "Switch profile" dialog, when open.
	profiles *profileDialog
	// popup is the modal for a half-done failure; started is set once this
	// session has worked, so a later credentials failure means expiry.
	popup   *failurePopup
	started bool
	// profileCache holds what the profile dialog learned this session;
	// profileChecks runs its checks.
	profileCache  map[string]profileOutcome
	profileChecks *checker
	// newClient, listProfiles and profileInfo default to the AWS
	// implementations.
	newClient    clientFactory
	listProfiles profileLister
	profileInfo  profileInfoLoader
}

// NewApp creates the root app model.
func NewApp(client *awsClient.Client) App {
	b := newBucketsModel(client)
	a := App{
		client:  client,
		screen:  screenBuckets,
		buckets: b,
		users:   newUsersModel(client),
		access:  b.access,
	}
	a.users.record = a.access
	return a
}

func (a App) Init() tea.Cmd {
	if a.buckets.directBucket {
		return stampCmd(a.session, tea.Batch(
			a.buckets.spinner.Tick,
			a.buckets.loadDirectBucketMetadata(),
			a.buckets.loadBrowse(),
			a.buckets.loadPrefixes(),
			a.buckets.loadBucketUsers(),
			loadOwnAccess(a.client),
		))
	}
	return stampCmd(a.session, tea.Batch(a.buckets.init(), loadOwnAccess(a.client), loadRecentBuckets(a.client), a.loadProfileNames()))
}

// Update unwraps a result from a command of this session and drops one
// from an earlier session (before a profile switch), so a stale result never
// reaches the new client's screens or access record. Commands it returns are
// stamped with the current session.
func (a App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if s, ok := msg.(sessionMsg); ok {
		if s.session != a.session {
			return a, nil
		}
		msg = s.msg
	}
	before := a.errorSlots()
	next, cmd := a.handle(msg)
	app := next.(App)
	app.openPopup(before)
	switch m := msg.(type) {
	case bucketsLoadedMsg, browseLoadedMsg:
		app.started = true
	case usersResultMsg:
		app.started = app.started || m.err == nil
	}
	if app.buckets.listDenied {
		app.started = true
	}
	return app, stampCmd(app.session, cmd)
}

func (a App) handle(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		a.width = size.Width
		a.height = size.Height
		// The top bar takes one line; panels fill the rest.
		a.buckets.width = size.Width
		a.buckets.height = max(1, size.Height-1)
		a.users.width = size.Width
		a.users.height = max(1, size.Height-1)
		a.buckets.filePicker.width = size.Width
		a.buckets.filePicker.height = max(1, size.Height-1)
		return a, nil
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		if a.quitPrompt {
			a.quitPrompt = false
			if k.String() == "y" {
				a.buckets.quitAfterCancel = true
				cmd := a.cancelOperation()
				return a, cmd
			}
			return a, nil
		}
		if a.popup != nil && k.String() != "ctrl+c" {
			if !a.popup.update(k) {
				a.popup = nil
			}
			return a, nil
		}
		if a.profiles != nil && k.String() != "ctrl+c" {
			next, cmd, _ := a.updateProfiles(k)
			return next, cmd
		}
		if a.commands != nil && k.String() != "ctrl+c" {
			run, open, denied := a.commands.update(k)
			if !open {
				a.commands = nil
			}
			if denied != "" {
				a.setStatus(denied)
				return a, nil
			}
			if run != nil {
				return a.handle(keyMsgFor(run.press))
			}
			return a, nil
		}
		if k.String() == "ctrl+c" && a.operationActive() {
			cmd := a.cancelOperation()
			return a, cmd
		}
		if k.String() == "q" && a.operationActive() {
			a.quitPrompt = true
			return a, nil
		}
		if !a.isTextInputActive() {
			switch k.String() {
			case "q", "ctrl+c":
				return a, tea.Quit
			case "?":
				// ? lists the commands of the current screen.
				if id := a.currentScreenID(); id != screenNone {
					bucket, prefix := a.scope()
					a.commands = newCommandsPanel(id, a.access, bucket, prefix)
					if a.visibleError() != nil {
						a.commands.addErrorDetails()
					}
				}
				return a, nil
			case "p":
				if a.operationActive() || a.currentScreenID() == screenNone {
					break
				}
				cmd := a.openProfiles()
				return a, cmd
			case "U":
				a.screen = screenUsers
				if len(a.users.items) == 0 {
					cmd := a.users.init()
					return a, cmd
				}
				return a, nil
			case "b":
				a.screen = screenBuckets
				return a, nil
			}
		}
	}
	switch msg.(type) {
	case profileNamesMsg:
		a.buckets.otherProfiles = hasOtherProfile(msg.(profileNamesMsg).names, profileName(a.client))
		return a, nil
	case profilesLoadedMsg, profileIdentityMsg, profileSwitchedMsg:
		if id, ok := msg.(profileIdentityMsg); ok && a.profiles == nil {
			// Cached for the next time the dialog opens.
			if a.profileCache != nil {
				a.profileCache[id.profile] = id.outcome
			}
			return a, nil
		}
		if a.profiles == nil {
			return a, nil
		}
		next, cmd, _ := a.updateProfiles(msg)
		return next, cmd
	}
	a.learn(msg)
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case ownAccessMsg:
		if msg.err == nil && msg.access.Managed {
			cmd = a.buckets.setOwnBuckets(msg.access.Buckets)
		}
	case probeResultMsg, listCheckMsg:
		// Recorded by learn.
	case recentLoadedMsg, bucketRegionMsg, bucketOpenResolvedMsg, folderFocusMsg:
		a.buckets, cmd = a.buckets.update(msg)
	case bucketDeleteCompleteMsg, bucketsLoadedMsg, bucketStatsMsg, bucketNotEmptyMsg, deleteProgressMsg, prefixesLoadedMsg, browseLoadedMsg, browseFolderCreatedMsg, folderCountedMsg, folderDeleteProgressMsg, selectionDeleteProgressMsg, downloadDoneMsg, uploadDoneMsg, bucketUsersLoadedMsg, userPickerLoadedMsg, bucketAccessUpdatedMsg, directBucketMetadataLoadedMsg, bucketErrorMsg, operationDoneMsg, urlUploadDoneMsg, urlUploadErrMsg, urlUploadResolvedMsg, urlUploadResolveFailedMsg, urlUploadProgressTickMsg, sharePreparedMsg, shareGeneratedMsg, shareClosedMsg, transferTickMsg, transferCheckedMsg:
		a.buckets, cmd = a.buckets.update(msg)
		if result, ok := msg.(bucketAccessUpdatedMsg); ok && result.bucket == a.buckets.currentBucketName() && a.users.detailUser != "" {
			var refresh tea.Cmd
			a.users, refresh = a.users.loadAccess()
			cmd = tea.Batch(cmd, refresh)
		}
	case usersResultMsg, usersLoadedMsg, credentialsMsg, userAccessLoadedMsg, createBucketPickerLoadedMsg, detailBucketPickerLoadedMsg, accessUpdatedMsg:
		a.users, cmd = a.users.update(msg)
		if result, ok := msg.(usersResultMsg); ok && result.kind == "permission" && result.err == nil && a.buckets.mode == bucketDetail && len(a.buckets.items) > 0 {
			a.buckets.bucketUsersLoading = true
			cmd = tea.Batch(cmd, a.buckets.loadBucketUsers())
		}
	case errMsg:
		if a.screen == screenUsers {
			a.users, cmd = a.users.update(msg)
		} else {
			a.buckets, cmd = a.buckets.update(msg)
		}
	default:
		if a.screen == screenUsers || a.screen == screenUserDetail || a.screen == screenCreateUser || a.screen == screenCredentials {
			if k, ok := msg.(tea.KeyMsg); ok && (k.String() == "esc" || k.String() == "left" || k.String() == "h") && a.users.mode == usersList && !a.users.ownsInput() && a.users.filter.query == "" {
				a.screen = screenBuckets
				return a, nil
			}
			a.users, cmd = a.users.update(msg)
		} else {
			a.buckets, cmd = a.buckets.update(msg)
		}
	}
	if a.buckets.quitAfterCancel && !a.operationActive() {
		if a.users.mode == usersShowCreds && a.users.creds.secretKey != "" {
			a.buckets.quitAfterCancel = false
			a.users.creds.message = "Save the new credentials before quitting."
			return a, cmd
		}
		return a, tea.Quit
	}
	return a, cmd
}

func (a App) operationActive() bool {
	return a.users.mutating || a.buckets.mutationPending || a.buckets.transferSnap != nil || a.buckets.bulkDeleting || a.buckets.urlUpload != nil && a.buckets.urlUpload.Active()
}

func (a *App) cancelOperation() tea.Cmd {
	if a.users.mutating {
		updated, cmd := a.users.update(tea.KeyMsg{Type: tea.KeyCtrlC})
		a.users = updated
		return cmd
	}
	a.buckets.cancelling = true
	if a.buckets.mutationCancel != nil {
		a.buckets.mutationCancel()
	}
	if a.buckets.transferCancel != nil {
		a.buckets.transferCancel()
	}
	if a.buckets.bulkDeleteCancel != nil {
		a.buckets.bulkDeleteCancel()
	}
	if a.buckets.urlUpload != nil {
		updated, cmd := a.buckets.urlUpload.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
		a.buckets.urlUpload = &updated
		return cmd
	}
	return nil
}

func (a App) usersScreen() bool {
	return a.screen == screenUsers || a.screen == screenUserDetail || a.screen == screenCreateUser || a.screen == screenCredentials
}

// View is the frame Bubble Tea draws. render builds it from screens that
// show external text only through clean; safetext.Terminal then escapes
// anything a screen missed, keeping only s3m's own colours and newlines.
func (a App) View() string {
	frame := a.render()
	if safe := safetext.Terminal(frame); safe != frame {
		width, height := a.width, a.height
		if width <= 0 {
			width = 80
		}
		if height <= 0 {
			height = 24
		}
		return fitTerminal(safe, width, height)
	}
	return frame
}

func (a App) render() string {
	if a.width > 0 && (a.width < 60 || a.height < 12) {
		return fitTerminal("Resize to at least 60 columns and 12 lines. Your place is preserved.", a.width, a.height)
	}
	width, height := a.width, a.height
	if width <= 0 {
		width = 80
	}
	if height <= 0 {
		height = 24
	}
	bodyHeight := max(1, height-1)
	var content string
	if a.usersScreen() {
		content = a.users.view()
	} else {
		content = a.buckets.view()
	}
	content = fitTerminal(content, width, bodyHeight)
	switch {
	case a.popup != nil:
		content = a.popup.render(content, width, bodyHeight)
	case a.quitPrompt:
		content = renderDialog(content, panel{tabs: []string{"Cancel task and quit?"}, footer: "y: Cancel and quit after completion  Any other key: Stay"},
			"Completed changes will remain. Stay to continue monitoring.", width, bodyHeight, 60, 0)
	case a.commands != nil:
		content = a.commands.render(content, width, bodyHeight)
	case a.profiles != nil:
		content = a.profiles.render(content, width, bodyHeight)
	}
	return fitTerminal(a.topBar(width)+"\n"+content, width, height)
}

// topBar is "s3m" (with a dim "dev" tag on development builds) on the
// left, and "<identity> · <access summary> · profile <name>" on the right.
// The bucket is not repeated: the panel's s3:// line shows where you are.
func (a App) topBar(width int) string {
	identity, profile := "", "default"
	if a.client != nil {
		identity = callerIdentityName(a.client.CallerARN)
		if a.client.Profile != "" {
			profile = clean(a.client.Profile)
		}
	}
	return topBarLine(isDevVersion(buildinfo.Version), identity, a.accessSummary(), profile, width)
}

// callerIdentityName is the name to show for the caller ARN: the IAM user
// name, the role name of an assumed role, the federated user name, or
// "root". Empty when the ARN is unknown.
func callerIdentityName(arn string) string {
	_, resource, ok := strings.Cut(arn, ":"+"iam::")
	if !ok {
		_, resource, ok = strings.Cut(arn, ":sts::")
	}
	if !ok {
		return ""
	}
	// resource is "<account>:<type>/<path...>/<name>" or "<account>:root".
	_, resource, _ = strings.Cut(resource, ":")
	kind, rest, _ := strings.Cut(resource, "/")
	switch kind {
	case "root":
		return "root"
	case "user", "federated-user":
		if slash := strings.LastIndex(rest, "/"); slash >= 0 {
			rest = rest[slash+1:]
		}
		return clean(rest)
	case "assumed-role":
		role, _, _ := strings.Cut(rest, "/")
		return clean(role)
	case "role":
		if slash := strings.LastIndex(rest, "/"); slash >= 0 {
			rest = rest[slash+1:]
		}
		return clean(rest)
	}
	return ""
}

// topBarParts picks the right-hand parts that fit beside a left side
// leftWidth wide: the profile is dropped first, then the summary; the
// identity is never dropped. The profile shows only when it differs from
// the identity.
func topBarParts(identity, summary, profile string, leftWidth, width int) (withSummary, withProfile bool) {
	room := width - leftWidth - 2
	fits := func(parts ...string) bool {
		var kept []string
		for _, p := range parts {
			if p != "" {
				kept = append(kept, p)
			}
		}
		return ansi.StringWidth(strings.Join(kept, " · ")) <= room
	}
	showProfile := profile != "" && profile != identity
	switch {
	case showProfile && fits(identity, summary, "profile "+profile):
		return summary != "", true
	case fits(identity, summary):
		return summary != "", false
	}
	return false, false
}

// topBarLine renders the top bar. The level of access is coloured by its
// tone (green, blue for read-only, amber for a problem), but the words say
// the same; the identity is bold, separators and the profile dim.
func topBarLine(dev bool, identity string, summary accessSummary, profile string, width int) string {
	left := topBarBrandStyle.Render("s3m")
	if dev {
		left += " " + dimStyle.Render("dev")
	}
	withSummary, withProfile := topBarParts(identity, summary.label, profile, ansi.StringWidth(left), width)
	sep := dimStyle.Render(" · ")
	var parts []string
	if identity != "" {
		parts = append(parts, strongStyle.Render(identity))
	}
	if withSummary {
		parts = append(parts, summaryStyle(summary.tone).Render(summary.label))
	}
	if withProfile {
		parts = append(parts, dimStyle.Render("profile "+profile))
	}
	return topBar(left, strings.Join(parts, sep), width)
}

// isDevVersion reports whether version is a development build: the
// default "dev", a "-dev" pre-release, a git describe "-g<sha>", or a dirty
// tree.
func isDevVersion(version string) bool {
	return version == "dev" || strings.Contains(version, "-dev") || strings.Contains(version, "dirty") || gitDescribe.MatchString(version)
}

var gitDescribe = regexp.MustCompile(`-g[0-9a-f]{7,}`)

// scope is the bucket and folder whose capabilities the current screen
// uses: the open bucket and folder, or the account.
func (a App) scope() (bucket, prefix string) {
	if a.usersScreen() {
		return "", ""
	}
	return a.buckets.openScope()
}

// setStatus shows text on the current screen's status line.
func (a *App) setStatus(text string) {
	if a.usersScreen() {
		a.users.message = text
		a.users.messageErr = nil
		a.users.messageError = false
		return
	}
	if a.buckets.mode == bucketsList {
		a.buckets.message = text
		return
	}
	a.buckets.detailMessage = text
}

// accessSummary summarises access for the open bucket and folder, or for the
// account outside a bucket.
func (a App) accessSummary() accessSummary {
	bucket, prefix := "", ""
	if a.screen == screenBuckets || a.screen == screenBucketDetail {
		bucket, prefix = a.buckets.openScope()
	}
	if bucket == "" {
		return a.keySummary()
	}
	return a.access.Summary(bucket, prefix)
}

// keySummary describes the key outside a bucket: how many buckets it can
// see (from the list, or the fallback list while listing is denied) and
// whether it may manage IAM users ("admin"). Empty until the list loads.
func (a App) keySummary() accessSummary {
	b := a.buckets
	if b.listDenied && len(b.fullBucketsOrItems()) == 0 {
		return accessSummary{label: "can't list buckets", tone: toneWarn}
	}
	if b.loading && len(b.fullBucketsOrItems()) == 0 {
		return accessSummary{}
	}
	parts := []string{plural(len(b.fullBucketsOrItems()), "bucket")}
	switch st, _, _ := a.access.State("", "", capManageUsers); st {
	case stateAllowed:
		parts = append(parts, "admin")
	case stateDenied:
		parts = append(parts, "no admin")
	}
	return accessSummary{label: strings.Join(parts, " · "), tone: toneDim}
}

// currentScreenID is the screen whose Commands panel m opens, or
// screenNone when a dialog or text field is active.
func (a App) currentScreenID() screenID {
	if a.usersScreen() {
		switch a.users.mode {
		case usersList:
			return screenIDUsers
		case usersDetail:
			return screenIDUserAccess
		case usersKeys:
			return screenIDUserKeys
		}
		return screenNone
	}
	b := a.buckets
	if b.inspectText != "" || b.filePanel != nil {
		return screenNone
	}
	switch b.mode {
	case bucketsList:
		return screenIDBuckets
	case bucketDetail:
		if b.transferSnap != nil || b.bulkDeleting || b.showFilePicker || b.share != nil || b.urlUpload != nil || b.transferReview != nil {
			return screenNone
		}
		switch b.detailTab {
		case 1:
			return screenIDAccess
		case 2:
			return screenIDDetails
		}
		return screenIDFiles
	}
	return screenNone
}

func (a App) isTextInputActive() bool {
	if a.screen == screenUsers || a.screen == screenUserDetail || a.screen == screenCreateUser || a.screen == screenCredentials {
		return a.users.ownsInput()
	}
	return a.buckets.ownsInput()
}

// Message types

type errMsg struct{ err error }

type bucketsLoadedMsg struct {
	buckets []bucketItem
	request uint64
}

type bucketStatsMsg struct {
	name      string
	objects   int64
	sizeBytes int64
	known     bool
	updated   time.Time
	err       error
}

type bucketNotEmptyMsg struct {
	name   string
	region string
}

type deleteProgressMsg struct {
	deleted int64
}

type usersLoadedMsg struct {
	users []userItem
}

type prefixesLoadedMsg struct {
	bucket     string
	prefixes   []prefixItem
	request    uint64
	rootPublic bool
	known      bool
	policyErr  error // set when known is false because the policy read was denied
}

type credentialsMsg struct {
	accessKeyID string
	secretKey   string
	username    string
}

// operationDoneMsg reports a finished change. caps, bucket and prefix say
// which capabilities it proved; empty bucket and prefix mean the open ones.
type operationDoneMsg struct {
	message        string
	caps           []capability
	bucket, prefix string
}

type browseLoadedMsg struct {
	items   []awsClient.BrowseItem
	bucket  string
	prefix  string
	request uint64
}

type browseFolderCreatedMsg struct {
	prefix  string
	message string
}

type folderCountedMsg struct {
	bucket      bucketItem
	prefix      string
	request     uint64
	name        string
	key         string
	count       int64
	isPublic    bool
	publicKnown bool
}

type folderDeleteProgressMsg struct {
	deleted int64
}

type selectionDeleteProgressMsg struct {
	deleted int64
}

type downloadDoneMsg struct {
	filename string
	path     string
}

type uploadDoneMsg struct {
	filename string
}

type userAccessLoadedMsg struct {
	username string
	access   []model.BucketAccess
}

type createBucketPickerLoadedMsg struct {
	items []bucketItem
}

type detailBucketPickerLoadedMsg struct {
	username string
	items    []bucketItem
}

type accessUpdatedMsg struct {
	username string
	access   []model.BucketAccess
	message  string
}

type bucketUsersLoadedMsg struct {
	bucket  string
	users   []model.UserPermission
	err     error
	request uint64
}

type userPickerLoadedMsg struct {
	bucket string
	items  []userItem
}

type bucketAccessUpdatedMsg struct {
	bucket  string
	message string
	users   []model.UserPermission
}

// directBucketMetadataLoadedMsg carries the bucket's metadata and the
// errors behind any part that could not be read; they feed the access record.
type directBucketMetadataLoadedMsg struct {
	bucket    bucketItem
	request   uint64
	listErr   error // ListBuckets, in --bucket mode
	statsErr  error // CloudWatch statistics
	publicErr error // public access block
}

// prog holds the running tea.Program so goroutines can send progress messages.
var prog *tea.Program

// Run starts the TUI.
func Run(profile, region, bucket string, noProbe bool) error {
	ctx := context.Background()
	client, err := awsClient.NewClient(ctx, profile, region)
	if err != nil {
		return err
	}
	if noProbe {
		client.DisableProbes()
	}

	var app App
	if bucket != "" {
		app = NewAppForBucket(ctx, client, bucket)
	} else {
		app = NewApp(client)
	}
	p := tea.NewProgram(app, tea.WithAltScreen())
	prog = p
	_, err = p.Run()
	return err
}

// NewAppForBucket creates an App pre-seeded with a single bucket and opens
// directly in bucket detail mode. Used when credentials cannot list buckets.
func NewAppForBucket(ctx context.Context, client *awsClient.Client, bucket string) App {
	// Resolve bucket region via HeadBucket so users never need to pass --region
	// manually. Falls back to the client's configured region only if the
	// HeadBucket probe fails (unreachable endpoint, bucket missing, etc.).
	bucketRegion, err := client.GetBucketRegion(ctx, bucket)
	if err != nil || bucketRegion == "" {
		bucketRegion = client.Region
	}
	b := newBucketsModel(client)
	b.items = []bucketItem{{name: bucket, region: bucketRegion}}
	b.cursor = 0
	b.mode = bucketDetail
	b.loading = true
	b.bucketUsersLoading = true
	b.directBucket = true
	a := App{
		client:  client,
		screen:  screenBucketDetail,
		buckets: b,
		users:   newUsersModel(client),
		access:  b.access,
	}
	a.users.record = a.access
	return a
}

// visibleError is the error the current screen shows, if any.
func (a App) visibleError() error {
	if a.usersScreen() {
		return a.users.visibleError()
	}
	return a.buckets.visibleError()
}
