package tui

import (
	"context"
	"errors"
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
		// deferred marks a credential_process profile that is checked only
		// when focused, because its command may prompt.
		deferred bool
	}
)

// profileDialog is the p "Switch profile" dialog.
type profileDialog struct {
	names     []string
	cursor    int
	current   string
	loading   bool
	loadErr   error
	ident     map[string]profileOutcome // the App's session cache
	switching string                    // profile being signed in to
	err       error                     // the last switch failure
	details   bool                      // e shows the failure in full
}

type profilesLoadedMsg struct {
	names []string
	err   error
}

// profileNamesMsg carries the profile names read at startup, so the empty
// bucket list can offer a profile switch only when there is another.
type profileNamesMsg struct {
	names []string
}

// loadProfileNames reads the profile names (section names only, no keys).
func (a App) loadProfileNames() tea.Cmd {
	list := a.listProfiles
	if list == nil {
		list = awsClient.ListProfiles
	}
	return func() tea.Msg {
		names, _ := list()
		return profileNamesMsg{names: names}
	}
}

// hasOtherProfile reports whether names holds a profile besides current.
func hasOtherProfile(names []string, current string) bool {
	for _, n := range names {
		if n != current {
			return true
		}
	}
	return false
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

func (a App) clientFactory() clientFactory {
	if a.newClient != nil {
		return a.newClient
	}
	return awsClient.NewClient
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
	a.profiles = &profileDialog{loading: true, current: current, names: []string{current}, ident: a.profileCache}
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
// profiles are left for focus.
func (a *App) resolveAll(force bool) tea.Cmd {
	d := a.profiles
	if d == nil {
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
		cmds = append(cmds, a.resolveProfile(name, false))
	}
	return tea.Batch(cmds...)
}

// resolveFocused checks a credential_process profile when it is focused.
func (a *App) resolveFocused() tea.Cmd {
	d := a.profiles
	if d == nil || d.cursor < 0 || d.cursor >= len(d.names) {
		return nil
	}
	profile := d.names[d.cursor]
	if o, known := d.ident[profile]; known && !o.deferred {
		return nil
	}
	return a.resolveProfile(profile, true)
}

// resolveProfile reads the profile's kind and region from the shared config,
// then, unless it is a credential_process profile that is not focused or
// needs an MFA code, signs in (STS identity) with a short timeout and, only
// when that succeeds, asks for one bucket with ListBuckets. Both are
// read-only. The current profile reuses its client. The account ID is never
// kept.
func (a *App) resolveProfile(profile string, focused bool) tea.Cmd {
	d := a.profiles
	prev := d.ident[profile]
	d.ident[profile] = profileOutcome{resolving: true, identity: prev.identity, info: prev.info}
	factory, loadInfo := a.clientFactory(), a.profileInfo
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
		if info, err := loadInfo(ctx, profile); err == nil {
			out.info = info
		}
		if out.info.CredentialProcess && !focused && current == nil {
			out.deferred = true
			return profileIdentityMsg{profile: profile, outcome: out}
		}
		if out.info.NeedsMFA && current == nil {
			out.err = errNeedsMFA
			return profileIdentityMsg{profile: profile, outcome: out}
		}
		client := current
		if client == nil {
			signIn, cancel := context.WithTimeout(ctx, profileIdentityTimeout)
			c, err := factory(signIn, profile, "")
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

// updateProfiles handles a message while the dialog is open. handled is
// false for messages the rest of the app should still see.
func (a App) updateProfiles(msg tea.Msg) (App, tea.Cmd, bool) {
	d := a.profiles
	switch msg := msg.(type) {
	case profilesLoadedMsg:
		a.buckets.otherProfiles = hasOtherProfile(msg.names, d.current)
		d.loading = false
		d.loadErr = msg.err
		names := msg.names
		found := false
		for _, n := range names {
			found = found || n == d.current
		}
		if !found {
			names = append([]string{d.current}, names...)
		}
		d.names = names
		for i, n := range names {
			if n == d.current {
				d.cursor = i
			}
		}
		return a, a.resolveAll(false), true
	case profileIdentityMsg:
		d.ident[msg.profile] = msg.outcome
		return a, nil, true
	case profileSwitchedMsg:
		if msg.profile != d.switching {
			return a, nil, true
		}
		d.switching = ""
		if msg.err != nil {
			d.err = msg.err
			return a, nil, true
		}
		next, cmd := a.switchTo(msg.client)
		return next, cmd, true
	case tea.KeyMsg:
		if d.switching != "" {
			if msg.String() == "esc" {
				// The sign-in result will be dropped.
				d.switching = ""
			}
			return a, nil, true
		}
		if d.details {
			if msg.String() == "esc" || msg.String() == "e" || msg.String() == "enter" {
				d.details = false
			}
			return a, nil, true
		}
		if next, ok := listMove(msg.String(), d.cursor, len(d.names), 10, true); ok {
			d.cursor = next
			return a, a.resolveFocused(), true
		}
		switch msg.String() {
		case "esc", "q", "p", "left", "h":
			a.profiles = nil
		case "r":
			// Check every profile again.
			return a, a.resolveAll(true), true
		case "e":
			if d.err != nil {
				d.details = true
			}
		case "enter", "right", "l":
			if d.loading || d.cursor < 0 || d.cursor >= len(d.names) {
				return a, nil, true
			}
			profile := d.names[d.cursor]
			if profile == d.current {
				a.profiles = nil
				return a, nil, true
			}
			d.err = nil
			d.switching = profile
			factory := a.clientFactory()
			return a, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), profileSwitchTimeout)
				defer cancel()
				client, err := factory(ctx, profile, "")
				return profileSwitchedMsg{profile: profile, client: client, err: err}
			}, true
		}
		return a, nil, true
	}
	return a, nil, false
}

// switchTo replaces the client everywhere it is held and starts a new
// session: the access record, every bucket and users state and the request
// counters start fresh, and results still on their way from the old client
// are dropped (see App.Update). The app returns to the bucket list, which
// loads for the new identity with its own policy and remembered buckets.
func (a App) switchTo(client *awsClient.Client) (App, tea.Cmd) {
	// Checks still waiting for the old client are cancelled; profile
	// checks still on their way will be dropped, so they are forgotten.
	a.buckets.checks.stop()
	a.profileChecks.stop()
	a.profileChecks = nil
	for name, o := range a.profileCache {
		if o.resolving {
			delete(a.profileCache, name)
		}
	}
	b := newBucketsModel(client)
	b.width, b.height = a.buckets.width, a.buckets.height
	b.filePicker.width, b.filePicker.height = a.buckets.filePicker.width, a.buckets.filePicker.height
	b.message = "Switched to profile " + profileName(client) + "."
	u := newUsersModel(client)
	u.width, u.height = a.users.width, a.users.height
	u.record = b.access
	a.client = client
	a.buckets = b
	a.users = u
	a.access = b.access
	a.screen = screenBuckets
	a.commands = nil
	a.profiles = nil
	a.quitPrompt = false
	a.session++
	return a, tea.Batch(b.init(), loadOwnAccess(client), loadRecentBuckets(client))
}

// profileDialogWidth is the dialog's preferred width.
const profileDialogWidth = 96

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
	case o.deferred:
		add("checks when selected", dimStyle.Render)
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
	dw := dialogWidth(width, profileDialogWidth)
	inner := innerWidth(dw)
	p := panel{tabs: []string{"Switch profile"}, hints: []keyHint{{"Enter", "switch"}, {"r", "check again"}, {"Esc", "cancel"}}, keepLast: true}
	if d.details && d.err != nil {
		p.hints = []keyHint{{"Esc", "back"}}
		return renderDialog(base, p, errorDetails(d.err), width, height, profileDialogWidth, 0)
	}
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
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+label+"  "+truncate(plainNote, room), inner)))
			continue
		}
		if ansi.StringWidth(plainNote) > room {
			note = dimStyle.Render(truncate(plainNote, room))
		}
		lines = append(lines, "  "+label+"  "+note)
	}
	switch {
	case d.switching != "":
		p.status = "Signing in to " + clean(d.switching) + "…"
	case d.err != nil && isDenial(d.err):
		lines = append(lines, "")
		lines = append(lines, noticeLines(noticeTitle, append(denialLines(d.err, "You're still on the current profile."), "e: Details"), inner)...)
	case d.err != nil:
		p.status = errorStatus(d.err, "e", inner)
	case d.loadErr != nil:
		p.status = dimStyle.Render(truncate("Some profiles could not be read: "+errorLine(d.loadErr), inner))
	}
	return renderDialog(base, p, strings.Join(lines, "\n"), width, height, profileDialogWidth, max(0, d.cursor-(height-6)))
}
