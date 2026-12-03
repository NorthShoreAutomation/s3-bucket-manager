package tui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// Timeouts for building a client for another profile.
const (
	profileIdentityTimeout = 5 * time.Second
	profileSwitchTimeout   = 30 * time.Second
)

// clientFactory builds a client for a profile; listProfiles reads the local
// profile names. Tests replace both.
type (
	clientFactory  func(ctx context.Context, profile, region string) (*awsClient.Client, error)
	profileLister  func() ([]string, error)
	profileOutcome struct {
		resolving bool
		identity  string
		err       error
	}
)

// profileDialog is the p "Switch profile" dialog.
type profileDialog struct {
	names     []string
	cursor    int
	current   string
	loading   bool
	loadErr   error
	ident     map[string]profileOutcome
	switching string // profile being signed in to
	err       error  // the last switch failure
	details   bool   // e shows the failure in full
}

type profilesLoadedMsg struct {
	names []string
	err   error
}

type profileIdentityMsg struct {
	profile, identity string
	err               error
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

// openProfiles opens the dialog and reads the profile names. Only the
// current profile's identity is known; others are resolved when focused.
func (a *App) openProfiles() tea.Cmd {
	current := profileName(a.client)
	identity := ""
	if a.client != nil {
		identity = callerIdentityName(a.client.CallerARN)
	}
	a.profiles = &profileDialog{loading: true, current: current, names: []string{current},
		ident: map[string]profileOutcome{current: {identity: identity}}}
	list := a.listProfiles
	if list == nil {
		list = awsClient.ListProfiles
	}
	return func() tea.Msg {
		names, err := list()
		return profilesLoadedMsg{names: names, err: err}
	}
}

// resolveFocused looks up the focused profile's identity once, with a
// short timeout. Profiles are never resolved eagerly: each sign-in may be
// slow or need MFA or SSO.
func (a *App) resolveFocused() tea.Cmd {
	d := a.profiles
	if d == nil || d.cursor < 0 || d.cursor >= len(d.names) {
		return nil
	}
	profile := d.names[d.cursor]
	if _, known := d.ident[profile]; known {
		return nil
	}
	d.ident[profile] = profileOutcome{resolving: true}
	factory := a.clientFactory()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), profileIdentityTimeout)
		defer cancel()
		client, err := factory(ctx, profile, "")
		if err != nil {
			return profileIdentityMsg{profile: profile, err: err}
		}
		return profileIdentityMsg{profile: profile, identity: callerIdentityName(client.CallerARN)}
	}
}

// updateProfiles handles a message while the dialog is open. handled is
// false for messages the rest of the app should still see.
func (a App) updateProfiles(msg tea.Msg) (App, tea.Cmd, bool) {
	d := a.profiles
	switch msg := msg.(type) {
	case profilesLoadedMsg:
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
		return a, nil, true
	case profileIdentityMsg:
		d.ident[msg.profile] = profileOutcome{identity: msg.identity, err: msg.err}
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
	// Checks still waiting for the old client are cancelled.
	a.buckets.checks.stop()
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

// render draws the dialog centred over base.
func (d profileDialog) render(base string, width, height int) string {
	dw := dialogWidth(width, 72)
	inner := innerWidth(dw)
	p := panel{tabs: []string{"Switch profile"}, hints: []keyHint{{"Enter", "switch"}, {"Esc", "cancel"}}, keepLast: true}
	if d.details && d.err != nil {
		p.hints = []keyHint{{"Esc", "back"}}
		return renderDialog(base, p, errorDetails(d.err), width, height, 72, 0)
	}
	nameWidth := 8
	for _, n := range d.names {
		nameWidth = max(nameWidth, ansi.StringWidth(clean(n)))
	}
	nameWidth = min(nameWidth, inner/2)
	var lines []string
	if d.loading {
		lines = append(lines, dimStyle.Render("Reading profiles…"))
	}
	for i, name := range d.names {
		o, known := d.ident[name]
		note := ""
		plainNote := ""
		switch {
		case !known:
		case o.resolving:
			note, plainNote = "…", "…"
		case o.err != nil:
			plainNote = "can't sign in — " + errorLine(o.err)
			note = dimStyle.Render(truncate(plainNote, max(4, inner-nameWidth-6)))
		default:
			note, plainNote = clean(o.identity), clean(o.identity)
		}
		if name == d.current {
			plainNote += "  (current)"
			note += dimStyle.Render("  (current)")
		}
		label := pad(middleTruncate(clean(name), nameWidth), nameWidth)
		if i == d.cursor {
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+label+"  "+truncate(plainNote, max(4, inner-nameWidth-4)), inner)))
			continue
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
	return renderDialog(base, p, strings.Join(lines, "\n"), width, height, 72, max(0, d.cursor-(height-6)))
}
