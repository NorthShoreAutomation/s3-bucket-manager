package tui

import (
	"context"
	"io"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/safetext"
)

type screen int

const (
	screenBuckets screen = iota
	screenBucketDetail
	screenUsers
)

// App is the root Bubble Tea model.
type App struct {
	client  *awsClient.Client
	screen  screen
	width   int
	height  int
	buckets bucketsModel
	users   usersModel
	// overlays are the dialogs over the screen, top last; see overlay.
	overlays []overlay
	// details are the open details of the visible screen's error. They
	// belong to the screen: drawn over it, under any overlay, and given
	// the keys the screen would get.
	details *errorDetailsView
	// access is the session access record, shared with the sub-models by
	// pointer and written only in Update.
	access *sessionAccess
	// session counts profile switches; command results carry it.
	session uint64
	// quitAfterCancel quits once the task the quit prompt cancelled has
	// stopped.
	quitAfterCancel bool
	// started is set once this session has worked, so a later
	// credentials failure means expiry (see failurePopup).
	started bool
	// profileCache holds what the profile dialog learned this session;
	// profileChecks runs its checks.
	profileCache  map[string]profileOutcome
	profileChecks *checker
	// homeProfile is the profile the session started on, as the dialog
	// first named it.
	homeProfile string
	// noProbe is --no-probe: every client the session builds has probes
	// off, not only the first (see clientFactory).
	noProbe bool
	// newClient, listProfiles and profileInfo default to the AWS
	// implementations.
	newClient    clientFactory
	listProfiles profileLister
	profileInfo  profileInfoLoader
	// start is the first loads, sent by Init. The constructors build it so
	// the sub-models know the requests it makes.
	start tea.Cmd
}

// NewApp creates the root app model.
func NewApp(client *awsClient.Client) App {
	a := App{screen: screenBuckets}
	a.newSession(client)
	a.start = tea.Batch(a.buckets.init(), loadOwnAccess(client), loadRecentBuckets(client))
	return a
}

// newSession gives the app fresh screens for client, sharing one new
// access record and checker.
func (a *App) newSession(client *awsClient.Client) {
	a.client = client
	a.access = newSessionAccess()
	a.buckets = newBuckets(client, a.access, newChecker())
	a.users = newUsers(client, a.access)
}

func (a App) Init() tea.Cmd {
	return stampCmd(a.session, a.start)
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
	if app.buckets.listingDenied() {
		app.started = true
	}
	return app, stampCmd(app.session, cmd)
}

func (a App) handle(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		a.width = size.Width
		a.height = size.Height
		a.resize()
		if a.screen == screenBuckets {
			// A taller list shows rows the first check did not reach.
			return a, a.buckets.checkShownList()
		}
		return a, nil
	}
	if k, ok := msg.(tea.KeyMsg); ok {
		if next, cmd, done := a.handleKey(k); done {
			return next, cmd
		}
	}
	a.learn(msg)
	var cmd tea.Cmd
	switch a.route(msg) {
	case toProfiles:
		return a.profileResult(msg)
	case toApp:
		if msg, ok := msg.(ownAccessMsg); ok && msg.err == nil && msg.access.Managed {
			cmd = a.buckets.setOwnBuckets(msg.access.Buckets)
		}
	case toBuckets:
		a.buckets, cmd = a.buckets.update(msg)
		if result, ok := msg.(bucketAccessUpdatedMsg); ok && result.bucket == a.buckets.currentBucketName() {
			var refresh tea.Cmd
			a.users, refresh = a.users.reloadAccess()
			cmd = tea.Batch(cmd, refresh)
		}
	case toUsers:
		a.users, cmd = a.users.update(msg)
		if msg, ok := msg.(usersResultMsg); ok && msg.kind == resultPermission && msg.err == nil {
			cmd = tea.Batch(cmd, a.buckets.reloadBucketUsers())
		}
	case toScreen:
		// The screen's error details first, then the screen.
		k := msg.(tea.KeyMsg)
		switch {
		case a.updateDetails(k):
		case a.usersScreen() && a.users.leavesOn(k):
			a.screen = screenBuckets
			return a, nil
		case a.usersScreen():
			a.users, cmd = a.users.update(k)
		default:
			a.buckets, cmd = a.buckets.update(k)
		}
	}
	if a.quitAfterCancel && !a.operationActive() {
		if a.users.blockQuit() {
			a.quitAfterCancel = false
			return a, cmd
		}
		return a, tea.Quit
	}
	return a, cmd
}

// target is the model a message goes to.
type target int

const (
	toScreen   target = iota // the visible screen: keys
	toBuckets                // the bucket screens, whatever is showing
	toUsers                  // the users screens
	toProfiles               // the profile dialog
	toApp                    // App itself: the access record
)

// route is where msg goes. Keys go to the visible screen and users
// results to the users screens. Everything else is the bucket screens',
// whatever is showing: their results, and the spinner ticks, cursor
// blinks and progress frames of their popups.
func (a App) route(msg tea.Msg) target {
	switch msg.(type) {
	case tea.KeyMsg:
		return toScreen
	case usersResultMsg:
		return toUsers
	case profilesLoadedMsg, profileIdentityMsg, profileSwitchedMsg:
		return toProfiles
	case ownAccessMsg, probeResultMsg, listCheckMsg:
		return toApp
	}
	return toBuckets
}

// resize gives the screens the area under the one-line top bar.
func (a *App) resize() {
	width, height := a.width, max(1, a.height-1)
	a.buckets.resize(width, height)
	a.users.resize(width, height)
}

func (a App) operationActive() bool {
	return a.users.busy() || a.buckets.busy()
}

func (a *App) cancelOperation() tea.Cmd {
	if a.users.busy() {
		a.users.cancel()
		return nil
	}
	return a.buckets.cancel()
}

func (a App) usersScreen() bool {
	return a.screen == screenUsers
}

// view is the frame Bubble Tea draws. render builds it from screens that
// show external text only through clean; safetext.Terminal then escapes
// anything a screen missed, keeping only s3m's own colours and newlines.
func (a App) View() string {
	frame := a.render()
	if safe := safetext.Terminal(frame); safe != frame {
		width, height := screenSize(a.width, a.height)
		return fitTerminal(safe, width, height)
	}
	return frame
}

func (a App) render() string {
	if a.width > 0 && (a.width < 60 || a.height < 12) {
		return fitTerminal("Resize to at least 60 columns and 12 lines. Your place is preserved.", a.width, a.height)
	}
	width, height := screenSize(a.width, a.height)
	bodyHeight := max(1, height-1)
	var content string
	if a.usersScreen() {
		content = a.users.view()
	} else {
		content = a.buckets.view()
	}
	content = fitTerminal(content, width, bodyHeight)
	if a.details != nil {
		content = a.details.render(content, width, bodyHeight)
	}
	if o := a.topOverlay(); o != nil {
		content = o.render(content, width, bodyHeight)
	}
	return fitTerminal(a.topBar(width)+"\n"+content, width, height)
}

// commandsRow is the kind of row under the cursor on screen id, for the
// keys that act on one kind of Access row.
func (a App) commandsRow(id screenID) rowKind {
	if id != screenIDAccess {
		return anyRow
	}
	return a.buckets.cursorRowKind()
}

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
		a.users.setStatus(text)
		return
	}
	a.buckets.setStatus(text)
}

// currentScreenID is the screen whose Commands panel m opens, or
// screenNone when a dialog or text field is active.
func (a App) currentScreenID() screenID {
	if a.usersScreen() {
		return a.users.screenID()
	}
	return a.buckets.screenID()
}

func (a App) isTextInputActive() bool {
	if a.details != nil {
		return true
	}
	if a.usersScreen() {
		return a.users.ownsInput()
	}
	return a.buckets.ownsInput()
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
	app = app.withNoProbe(noProbe)
	// Signing in above may prompt: the terminal is still the user's. From
	// here on it is the TUI's. The change is not undone on exit: requests
	// still running then must not reach the terminal either. Not on
	// Windows: see awsClient.DetachCredentialProcesses.
	var stderr io.Writer = os.Stderr
	input, _, err := detachTerminal()
	if err != nil {
		return err
	}
	if !awsClient.CredentialProcessesDetached() {
		// Bubble Tea's own stack trace reaches stderr; don't print it twice.
		stderr = nil
	}
	guard := &panicGuard{model: app}
	p := tea.NewProgram(guard, append([]tea.ProgramOption{tea.WithAltScreen()}, input...)...)
	prog = p
	return runGuarded(p, guard, stderr)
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
	a := App{screen: screenBucketDetail}
	a.newSession(client)
	a.start = tea.Batch(a.buckets.openDirect(bucket, bucketRegion), loadOwnAccess(client))
	return a
}

// visibleError is the error the current screen shows, if any.
func (a App) visibleError() error {
	if a.usersScreen() {
		return a.users.visibleError()
	}
	return a.buckets.visibleError()
}
