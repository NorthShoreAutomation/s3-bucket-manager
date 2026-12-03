package tui

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Timeouts for building a client for another profile.
const (
	profileIdentityTimeout = 5 * time.Second
	profileListTimeout     = 5 * time.Second
	profileSwitchTimeout   = 30 * time.Second
)

// clientFactory builds a client for a profile; listProfiles reads the local
// profile names; profileInfoLoader reads a profile's kind and region. Tests
// replace them.
type (
	clientFactory     func(ctx context.Context, profile, region string) (*awsClient.Client, error)
	profileLister     func() ([]string, error)
	profileInfoLoader func(ctx context.Context, profile string) (awsClient.ProfileInfo, error)
	// profileOutcome is what the dialog knows about a profile.
	profileOutcome struct {
		resolving bool
		identity  string
		err       error
		info      awsClient.ProfileInfo
		// lists is 1 when the profile can list buckets, -1 when it can't,
		// 0 when unknown.
		lists int
		// deferred marks a credential_process profile, which is never
		// checked in the background or on focus: its command may prompt on
		// the terminal Bubble Tea owns. It runs only when the user switches
		// to it with Enter. A profile whose settings can't be read is
		// deferred too, with unreadable set: it may be one.
		deferred   bool
		unreadable bool
		// active marks a deferred profile that is the one in use: it is
		// not re-checked from the dialog, and there is nothing to switch to.
		active bool
	}
)

// profileDialog is the p "Switch profile" dialog.
type profileDialog struct {
	names []string
	// listed marks the names that are sections in the shared files; home
	// is the profile the session started on.
	listed    map[string]bool
	home      string
	cursor    int
	current   string
	loading   bool
	loadErr   error
	ident     map[string]profileOutcome // the App's session cache
	switching string                    // profile being signed in to
	err       error                     // the last switch failure
}

type profilesLoadedMsg struct {
	names []string
	err   error
}

type profileIdentityMsg struct {
	profile string
	outcome profileOutcome
}

type profileSwitchedMsg struct {
	profile string
	client  *awsClient.Client
	err     error
}

// profileName is the name of the client's profile.
func profileName(client *awsClient.Client) string {
	if client == nil || client.Profile == "" {
		return "default"
	}
	return client.Profile
}

// clientFactory builds the clients for a profile switch and the dialog's
// checks. With --no-probe each one has probes off, like the first client.
func (a App) clientFactory() clientFactory {
	build := a.newClient
	if build == nil {
		build = awsClient.NewClient
	}
	if !a.noProbe {
		return build
	}
	return func(ctx context.Context, profile, region string) (*awsClient.Client, error) {
		c, err := build(ctx, profile, region)
		if c != nil {
			c.DisableProbes()
		}
		return c, err
	}
}

// withNoProbe sets --no-probe for every client the session builds after
// the first (Run turns it off on that one).
func (a App) withNoProbe(on bool) App {
	a.noProbe = on
	return a
}

// openProfiles opens the dialog and reads the profile names; every profile
// is then checked in the background (see resolveAll).
func (a *App) openProfiles() tea.Cmd {
	current := profileName(a.client)
	if a.profileCache == nil {
		a.profileCache = map[string]profileOutcome{}
	}
	if _, known := a.profileCache[current]; !known && a.client != nil {
		a.profileCache[current] = profileOutcome{identity: callerIdentityName(a.client.CallerARN)}
	}
	if a.homeProfile == "" {
		a.homeProfile = current
	}
	a.open(&profileDialog{loading: true, current: current, home: a.homeProfile, names: []string{current}, ident: a.profileCache})
	list := a.listProfiles
	if list == nil {
		list = awsClient.ListProfiles
	}
	return func() tea.Msg {
		names, err := list()
		return profilesLoadedMsg{names: names, err: err}
	}
}

// resolveAll checks every profile not yet known this session (all of them
// with force, for r), at most checkConcurrency at a time. credential_process
// profiles are not signed in to; they run only when switched to.
func (a *App) resolveAll(force bool) tea.Cmd {
	d, open := overlayOf[*profileDialog](*a)
	if !open {
		return nil
	}
	if a.profileChecks == nil {
		a.profileChecks = newChecker()
	}
	var cmds []tea.Cmd
	for _, name := range d.names {
		if o, known := d.ident[name]; known && !force && (o.lists != 0 || o.err != nil || o.resolving || o.deferred) {
			continue
		}
		cmds = append(cmds, a.resolveProfile(d, name))
	}
	return tea.Batch(cmds...)
}

// resolveProfile reads the profile's kind and region from the shared config,
// then, unless it is a credential_process profile (or its settings can't be
// read, so it may be one) or needs an MFA code, signs in (STS identity) with
// a short timeout and, only when that succeeds, asks for one bucket with
// ListBuckets. Both are read-only. The current profile reuses its client.
// The account ID is never kept.
func (a *App) resolveProfile(d *profileDialog, profile string) tea.Cmd {
	prev := d.ident[profile]
	d.ident[profile] = profileOutcome{resolving: true, identity: prev.identity, info: prev.info}
	factory, loadInfo, sdkProfile := a.clientFactory(), a.profileInfo, d.sdkProfile(profile)
	if loadInfo == nil {
		loadInfo = awsClient.LoadProfileInfo
	}
	var current *awsClient.Client
	if profile == d.current {
		current = a.client
	}
	checks := a.profileChecks
	if checks == nil {
		checks = newChecker()
		a.profileChecks = checks
	}
	return checks.run(func(ctx context.Context) tea.Msg {
		out := profileOutcome{}
		info, err := loadInfo(ctx, profile)
		switch {
		case err == nil:
			out.info = info
		case !errors.Is(err, awsClient.ErrProfileNotFound):
			// Its settings can't be read, so it may be a
			// credential_process profile.
			out.unreadable = true
		}
		if out.info.CredentialProcess || out.unreadable {
			// Any request may run its command: never from the dialog, not
			// even with the active client, whose cached credentials may
			// have expired. The active row keeps what the client knows.
			out.deferred = true
			if current != nil {
				out.active = true
				out.identity = callerIdentityName(current.CallerARN)
				if out.info.Kind == "" {
					out.info.Kind = callerKind(current.CallerARN)
				}
				if out.info.Region == "" {
					out.info.Region = current.Region
				}
			}
			return profileIdentityMsg{profile: profile, outcome: out}
		}
		if out.info.NeedsMFA && current == nil {
			out.err = errNeedsMFA
			return profileIdentityMsg{profile: profile, outcome: out}
		}
		client := current
		if client == nil {
			signIn, cancel := context.WithTimeout(ctx, profileIdentityTimeout)
			c, err := factory(signIn, sdkProfile, "")
			cancel()
			if err != nil || c == nil {
				if err == nil {
					err = errors.New("no client")
				}
				out.err = err
				return profileIdentityMsg{profile: profile, outcome: out}
			}
			client = c
		}
		out.identity = callerIdentityName(client.CallerARN)
		if out.info.Kind == "" {
			out.info.Kind = callerKind(client.CallerARN)
		}
		if out.info.Region == "" {
			out.info.Region = client.Region
		}
		if client.S3 != nil {
			list, cancel := context.WithTimeout(ctx, profileListTimeout)
			allowed, known, _ := client.CheckListBuckets(list)
			cancel()
			switch {
			case known && allowed:
				out.lists = 1
			case known:
				out.lists = -1
			}
		}
		return profileIdentityMsg{profile: profile, outcome: out}
	})
}

// sdkProfile is the profile name to build a client for row name. A
// "default" row with no [default] section is the environment's
// credentials: the SDK rejects an explicit "default" then, so it is built
// the way startup built it, with an empty profile.
func (d profileDialog) sdkProfile(name string) string {
	if name == "default" && d.listed != nil && !d.listed["default"] {
		return ""
	}
	return name
}

// errNeedsMFA stands in for a sign-in s3m does not attempt in the background.
var errNeedsMFA = errors.New("needs MFA")

// callerKind is the profile kind shown for a caller ARN when the shared
// config does not say: IAM user, role, SSO (an AWSReservedSSO_ role) or root.
func callerKind(arn string) string {
	switch {
	case strings.Contains(arn, ":assumed-role/AWSReservedSSO_"):
		return awsClient.ProfileSSO
	case strings.Contains(arn, ":assumed-role/"), strings.Contains(arn, ":role/"):
		return awsClient.ProfileRole
	case strings.Contains(arn, ":user/"):
		return awsClient.ProfileIAMUser
	case strings.HasSuffix(arn, ":root"):
		return "root"
	}
	return ""
}

// profileReason is the plain reason a profile could not be signed in to.
func profileReason(err error) string {
	if errors.Is(err, errNeedsMFA) {
		return "needs MFA"
	}
	if reason := awsClient.ProfileFailureReason(err); reason != "" {
		return reason
	}
	return "can't sign in — " + errorLine(err)
}

// profileResult handles a profile dialog result: for the open dialog, or
// an identity check kept for the next time it opens.
func (a App) profileResult(msg tea.Msg) (App, tea.Cmd) {
	d, open := overlayOf[*profileDialog](a)
	if open {
		return a.updateProfiles(d, msg)
	}
	if id, ok := msg.(profileIdentityMsg); ok && a.profileCache != nil {
		a.profileCache[id.profile] = id.outcome
	}
	return a, nil
}

// updateProfiles handles a message while dialog d is open.
func (a App) updateProfiles(d *profileDialog, msg tea.Msg) (App, tea.Cmd) {
	switch msg := msg.(type) {
	case profilesLoadedMsg:
		d.loading = false
		d.loadErr = msg.err
		names := msg.names
		d.listed = map[string]bool{}
		for _, n := range names {
			d.listed[n] = true
		}
		// The environment's credentials (no [default] section) stay
		// reachable after switching away from them.
		if d.home == "default" && !d.listed["default"] && d.current != "default" {
			names = append([]string{"default"}, names...)
		}
		if !d.listed[d.current] {
			names = append([]string{d.current}, names...)
		}
		d.names = names
		for i, n := range names {
			if n == d.current {
				d.cursor = i
			}
		}
		return a, a.resolveAll(false)
	case profileIdentityMsg:
		d.ident[msg.profile] = msg.outcome
		return a, nil
	case profileSwitchedMsg:
		if msg.profile != d.switching {
			return a, nil
		}
		d.switching = ""
		if msg.err != nil {
			d.err = msg.err
			return a, nil
		}
		next, cmd := a.switchTo(msg.client)
		return next, cmd
	case tea.KeyMsg:
		if d.switching != "" {
			if msg.String() == "esc" {
				// The sign-in result will be dropped.
				d.switching = ""
			}
			return a, nil
		}
		if next, ok := listMove(msg.String(), d.cursor, len(d.names), 10, true); ok {
			// Focus never signs in: see profileOutcome.deferred.
			d.cursor = next
			return a, nil
		}
		switch msg.String() {
		case "esc", "q", "p", "left", "h":
			a.close(d)
		case "r":
			// Check every profile again.
			return a, a.resolveAll(true)
		case "enter", "right", "l":
			if d.loading || d.cursor < 0 || d.cursor >= len(d.names) {
				return a, nil
			}
			profile := d.names[d.cursor]
			if profile == d.current {
				a.close(d)
				return a, nil
			}
			d.err = nil
			d.switching = profile
			factory, sdkProfile := a.clientFactory(), d.sdkProfile(profile)
			return a, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), profileSwitchTimeout)
				defer cancel()
				client, err := factory(ctx, sdkProfile, "")
				return profileSwitchedMsg{profile: profile, client: client, err: err}
			}
		}
		return a, nil
	}
	return a, nil
}

// switchTo replaces the client everywhere it is held and starts a new
// session: the access record, every bucket and users state and the request
// counters start fresh, and results still on their way from the old client
// are dropped (see App.Update). The app returns to the bucket list, which
// loads for the new identity with its own policy and remembered buckets.
func (a App) switchTo(client *awsClient.Client) (App, tea.Cmd) {
	// Checks still waiting for the old client are cancelled; profile
	// checks still on their way will be dropped, so they are forgotten.
	a.buckets.stopChecks()
	a.profileChecks.stop()
	a.profileChecks = nil
	for name, o := range a.profileCache {
		if o.resolving {
			delete(a.profileCache, name)
		}
	}
	a.newSession(client)
	a.buckets.setStatus("Switched to profile " + profileName(client) + ".")
	start := tea.Batch(a.buckets.init(), loadOwnAccess(client), loadRecentBuckets(client))
	if a.width > 0 || a.height > 0 {
		a.resize()
	}
	a.screen = screenBuckets
	a.details = nil
	// Dialogs close; a failure popup, and details opened from it, stay to
	// be read. Nothing opens over a dialog but the popup.
	keep := slices.IndexFunc(a.overlays, func(o overlay) bool {
		_, failure := o.(*failurePopup)
		return failure
	})
	if keep < 0 {
		a.overlays = nil
	} else {
		a.overlays = slices.Clone(a.overlays[keep:])
	}
	a.session++
	return a, start
}

// profileDetail is a profile row's detail text, plain and styled: identity,
// kind, region and whether it can list buckets, or why it can't sign in.
func profileDetail(o profileOutcome, known bool) (plain, styled string) {
	if !known {
		return "", ""
	}
	if o.resolving {
		return "checking…", dimStyle.Render("checking…")
	}
	var parts, styledParts []string
	add := func(text string, style func(...string) string) {
		if text == "" {
			return
		}
		parts = append(parts, text)
		styledParts = append(styledParts, style(text))
	}
	normal := func(s ...string) string { return strings.Join(s, "") }
	add(clean(o.identity), normal)
	add(clean(o.info.Kind), dimStyle.Render)
	add(clean(o.info.Region), dimStyle.Render)
	switch {
	case o.unreadable:
		add("settings unreadable, not checked", warningStyle.Render)
	case o.active:
		add("active, not re-checked here", dimStyle.Render)
	case o.deferred:
		add("checks when you switch", dimStyle.Render)
	case o.err != nil:
		add("✗ "+profileReason(o.err), errorStyle.Render)
	case o.lists > 0:
		add("✓ can list buckets", successStyle.Render)
	case o.lists < 0:
		add("✗ can't list buckets", warningStyle.Render)
	}
	return strings.Join(parts, " · "), strings.Join(styledParts, dimStyle.Render(" · "))
}

// render draws the dialog centred over base.
func (d profileDialog) render(base string, width, height int) string {
	inner := popupInner(popupLarge, width)
	f := popupFrame{title: "Switch profile", size: popupLarge, hints: []keyHint{{"Enter", "switch"}, {"r", "check again"}, {"Esc", "cancel"}}, keepLast: true, cursor: -1, fit: true}
	nameWidth := 8
	for _, n := range d.names {
		nameWidth = max(nameWidth, ansi.StringWidth(clean(n)))
	}
	nameWidth = min(nameWidth, inner/3)
	var lines []string
	if d.loading {
		lines = append(lines, dimStyle.Render("Reading profiles…"))
	}
	for i, name := range d.names {
		o, known := d.ident[name]
		plainNote, note := profileDetail(o, known)
		if name == d.current {
			plainNote += "  (current)"
			note += dimStyle.Render("  (current)")
		}
		room := max(4, inner-nameWidth-4)
		label := pad(middleTruncate(clean(name), nameWidth), nameWidth)
		if i == d.cursor {
			f.cursor = len(lines)
			lines = append(lines, cursorRow(label+"  "+truncate(plainNote, room), inner))
			continue
		}
		if ansi.StringWidth(plainNote) > room {
			note = dimStyle.Render(truncate(plainNote, room))
		}
		lines = append(lines, "  "+label+"  "+note)
	}
	switch {
	case d.switching != "":
		f.status = "Signing in to " + clean(d.switching) + "…"
	case d.err != nil && isDenial(d.err):
		lines = append(lines, "")
		lines = append(lines, denialNotice(d.err, "You're still on the current profile.", inner, "!")...)
	case d.err != nil:
		f.status = errorStatus(d.err, "!", inner)
	case d.loadErr != nil:
		f.status = dimStyle.Render(truncate("Some profiles could not be read: "+errorLine(d.loadErr), inner))
	}
	f.lines = lines
	return f.render(base, width, height)
}
