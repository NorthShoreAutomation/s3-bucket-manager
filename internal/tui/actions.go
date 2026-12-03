package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// screenID names a screen that has a Commands panel.
type screenID int

const (
	screenNone screenID = iota
	screenIDBuckets
	screenIDFiles
	screenIDAccess
	screenIDDetails
	screenIDUsers
	screenIDUserAccess
	screenIDUserKeys
)

var screenNames = map[screenID]string{
	screenIDBuckets:    "Buckets",
	screenIDFiles:      "Files",
	screenIDAccess:     "Access",
	screenIDDetails:    "Details",
	screenIDUsers:      "Users",
	screenIDUserAccess: "User access",
	screenIDUserKeys:   "Access keys",
}

// action is one command a screen offers. The Commands panel lists every
// action of the current screen; running one replays its key into the
// model, so the panel and the keyboard always do the same thing.
//
// need is the capability the action uses, or capNone. The session access
// record decides whether it is available, unknown or not permitted.
type action struct {
	key     string // key as shown
	press   string // key replayed when run, in tea.KeyMsg.String() form
	label   string
	group   string
	screens []screenID
	need    capability
}

func on(screens ...screenID) []screenID { return screens }

var (
	allScreens    = on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDDetails, screenIDUsers, screenIDUserAccess, screenIDUserKeys)
	listScreens   = on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDUsers, screenIDUserAccess, screenIDUserKeys)
	pagedScreens  = on(screenIDBuckets, screenIDFiles, screenIDUsers, screenIDUserAccess)
	bucketScreens = on(screenIDFiles, screenIDAccess, screenIDDetails)
)

// actionTable is every command, in priority order within its group.
// press "" marks a row that only explains a key (such as ↑ | k); Enter on it
// just closes the panel.
var actionTable = []action{
	// Bucket list
	{"Enter", "enter", "Open bucket", "Buckets", on(screenIDBuckets), capNone},
	{"o", "o", "Open bucket by name", "Buckets", on(screenIDBuckets), capNone},
	{"c", "c", "Create bucket", "Buckets", on(screenIDBuckets), capCreateBucket},
	{"x", "x", "Delete bucket", "Buckets", on(screenIDBuckets), capDeleteBucket},

	// Files
	{"Enter", "enter", "Open folder or file panel", "Files", on(screenIDFiles), capNone},
	{"d", "d", "Download", "Transfer", on(screenIDFiles), capDownload},
	{"u", "u", "Upload (this computer or URL)", "Transfer", on(screenIDFiles), capUpload},
	{"s", "s", "Share link", "Transfer", on(screenIDFiles), capShare},
	{"n", "n", "New folder", "Organise", on(screenIDFiles), capNewFolder},
	{"x", "x", "Delete focused or selected", "Organise", on(screenIDFiles), capDelete},
	{"Space", " ", "Select", "Organise", on(screenIDFiles), capNone},
	{"a", "a", "Select all shown or clear", "Organise", on(screenIDFiles), capNone},
	{"i", "i", "Show full path", "Info", on(screenIDFiles), capNone},

	// Access
	{"Enter | e", "e", "Review edit", "Access", on(screenIDAccess), capChangePublic},
	{"a", "a", "Add user", "Access", on(screenIDAccess), capManageUsers},
	{"x", "x", "Remove user", "Access", on(screenIDAccess), capManageUsers},

	// Users
	{"Enter", "enter", "Open bucket access", "Users", on(screenIDUsers), capNone},
	{"c", "c", "Create user", "Users", on(screenIDUsers), capManageUsers},
	{"e", "e", "Review permission", "Users", on(screenIDUsers), capManageUsers},
	{"a", "a", "Assign bucket", "Users", on(screenIDUsers), capManageUsers},
	{"K", "K", "Access keys", "Users", on(screenIDUsers), capManageKeys},
	{"x", "x", "Delete user", "Users", on(screenIDUsers), capManageUsers},
	{"R", "R", "Refresh s3m policies", "Admin", on(screenIDUsers), capManageUsers},
	{"e", "e", "Edit permission", "Bucket access", on(screenIDUserAccess), capManageUsers},
	{"a", "a", "Add bucket", "Bucket access", on(screenIDUserAccess), capManageUsers},
	{"x", "x", "Remove access", "Bucket access", on(screenIDUserAccess), capManageUsers},
	{"K", "K", "Access keys", "Bucket access", on(screenIDUserAccess), capManageKeys},
	{"c", "c", "Create key", "Keys", on(screenIDUserKeys), capManageKeys},
	{"t", "t", "Toggle active / inactive", "Keys", on(screenIDUserKeys), capManageKeys},
	{"x", "x", "Delete inactive key", "Keys", on(screenIDUserKeys), capManageKeys},

	// Navigation: the generic keys, last on every screen, listed only where
	// they work.
	{"↑ | k", "", "Up (wraps)", "Navigation", listScreens, capNone},
	{"↓ | j", "", "Down (wraps)", "Navigation", listScreens, capNone},
	{"Home / End", "", "First / last", "Navigation", listScreens, capNone},
	{"PgUp / PgDn", "", "Page up / down", "Navigation", pagedScreens, capNone},
	{"Enter | → | l", "enter", "Open", "Navigation", on(screenIDBuckets, screenIDFiles, screenIDUsers), capNone},
	{"Esc | ← | h", "esc", "Back", "Navigation", on(screenIDFiles, screenIDAccess, screenIDDetails, screenIDUsers, screenIDUserAccess, screenIDUserKeys), capNone},
	{"Tab", "tab", "Next view", "Navigation", bucketScreens, capNone},
	{"/", "/", "Filter", "Navigation", on(screenIDBuckets, screenIDFiles, screenIDUsers, screenIDUserAccess), capNone},
	{"r", "r", "Refresh", "Navigation", allScreens, capNone},
	{"p", "p", "Switch profile", "Navigation", allScreens, capNone},
	{"b", "b", "Buckets", "Navigation", on(screenIDUsers, screenIDUserAccess, screenIDUserKeys), capNone},
	{"U", "U", "Managed users", "Navigation", on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDDetails), capNone},
	{"q", "q", "Quit", "Navigation", allScreens, capNone},
}

// actionsFor lists the actions of a screen, grouped in table order.
func actionsFor(s screenID) []action {
	var groups []string
	byGroup := map[string][]action{}
	for _, a := range actionTable {
		for _, id := range a.screens {
			if id != s {
				continue
			}
			if _, ok := byGroup[a.group]; !ok {
				groups = append(groups, a.group)
			}
			byGroup[a.group] = append(byGroup[a.group], a)
		}
	}
	var out []action
	for _, g := range groups {
		out = append(out, byGroup[g]...)
	}
	return out
}

// keyMsgFor builds the key message that a key press would send.
func keyMsgFor(press string) tea.KeyMsg {
	switch press {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case " ":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(press)}
}

// commandsPanel is the "m More" overlay for one screen.
type commandsPanel struct {
	screen screenID
	items  []action
	status []actionStatus // per item
	cursor int
}

// actionStatus is an action's state in the current scope, with where a
// denial was learned.
type actionStatus struct {
	state    accessState
	reason   string
	checking bool // a check is on its way
}

// statusOf looks up the capability an action needs. Actions that need none
// are always available.
func statusOf(access *sessionAccess, bucket, prefix string, a action) actionStatus {
	if a.need == capNone {
		return actionStatus{state: stateAllowed}
	}
	v := access.view(bucket, prefix, a.need)
	if v.checking {
		return actionStatus{state: stateUnknown, checking: true}
	}
	return actionStatus{state: v.entry.state, reason: clean(v.entry.describe())}
}

// notPermittedText is the status line for a denied action.
func notPermittedText(a action, st actionStatus) string {
	text := a.label + " is not permitted with these credentials"
	if st.reason != "" {
		text += " (" + st.reason + ")"
	}
	return text + "."
}

// permittedHints drops the hints whose action on screen s is known denied
// in bucket/prefix. Allowed and unknown actions stay, in their order.
func permittedHints(hints []keyHint, s screenID, access *sessionAccess, bucket, prefix string) []keyHint {
	out := make([]keyHint, 0, len(hints))
	for _, h := range hints {
		if a, ok := actionForKey(s, h.key); ok && statusOf(access, bucket, prefix, a).state == stateDenied {
			continue
		}
		out = append(out, h)
	}
	return out
}

// gatedHint is a key hint and the capability of the action it runs, or
// capNone. The hint hides where that capability is known denied.
type gatedHint struct {
	keyHint
	need capability
}

// permitted drops the hints whose capability is known denied in
// bucket/prefix. Allowed and unknown actions stay, in their order.
func permitted(hints []gatedHint, access *sessionAccess, bucket, prefix string) []keyHint {
	out := make([]keyHint, 0, len(hints))
	for _, h := range hints {
		if h.need != capNone && access.view(bucket, prefix, h.need).entry.state == stateDenied {
			continue
		}
		out = append(out, h.keyHint)
	}
	return out
}

// actionForKey finds the capability-gated action bound to key on screen s.
func actionForKey(s screenID, key string) (action, bool) {
	for _, a := range actionTable {
		if a.need == capNone {
			continue
		}
		onScreen := false
		for _, id := range a.screens {
			onScreen = onScreen || id == s
		}
		if !onScreen {
			continue
		}
		for _, k := range strings.Split(a.key, " | ") {
			if k == key {
				return a, true
			}
		}
	}
	return action{}, false
}

func newCommandsPanel(s screenID, access *sessionAccess, bucket, prefix string) *commandsPanel {
	c := &commandsPanel{screen: s, items: actionsFor(s)}
	for _, a := range c.items {
		c.status = append(c.status, statusOf(access, bucket, prefix, a))
	}
	c.cursor, _ = c.selectable()
	return c
}

// selectable returns the first row that can run and the indices of every
// such row. Rows that only explain a key (Up, First / last, Page) are
// skipped by the cursor; not-permitted rows stay selectable so Enter can
// say why.
func (c commandsPanel) selectable() (int, []int) {
	var rows []int
	for i, a := range c.items {
		if a.press != "" {
			rows = append(rows, i)
		}
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return rows[0], rows
}

func (c commandsPanel) statusAt(i int) actionStatus {
	if i >= 0 && i < len(c.status) {
		return c.status[i]
	}
	return actionStatus{state: stateAllowed}
}

// update handles a key while the panel is open. It returns the action to
// run, if any, whether the panel stays open, and the reason when the chosen
// action is not permitted (it is then not run).
func (c *commandsPanel) update(msg tea.KeyMsg) (run *action, open bool, denied string) {
	_, rows := c.selectable()
	pos := 0
	for i, r := range rows {
		if r == c.cursor {
			pos = i
		}
	}
	if next, ok := listMove(msg.String(), pos, len(rows), 10, true); ok {
		if len(rows) > 0 {
			c.cursor = rows[next]
		}
		return nil, true, ""
	}
	switch msg.String() {
	case "enter":
		if c.cursor >= 0 && c.cursor < len(c.items) && c.items[c.cursor].press != "" {
			a := c.items[c.cursor]
			if st := c.statusAt(c.cursor); st.state == stateDenied {
				return nil, false, notPermittedText(a, st)
			}
			return &a, false, ""
		}
		return nil, false, ""
	case "esc", "?", "q":
		return nil, false, ""
	}
	return nil, true, ""
}

// render draws the panel centred over base. Available rows are plain; a
// row whose access is unknown carries a dim note; a not-permitted row is dim with a red
// dot and the reason.
func (c commandsPanel) render(base string, width, height int) string {
	keyWidth, labelWidth := 0, 0
	for i, a := range c.items {
		keyWidth = max(keyWidth, ansi.StringWidth(a.key))
		if c.statusAt(i).state != stateAllowed {
			labelWidth = max(labelWidth, ansi.StringWidth(a.label))
		}
	}
	inner := popupInner(popupLarge, width)
	var lines []string
	cursorLine := 0
	group := ""
	for i, a := range c.items {
		if a.group != group {
			if group != "" {
				lines = append(lines, "")
			}
			group = a.group
			lines = append(lines, section(group))
		}
		st := c.statusAt(i)
		note := ""
		switch st.state {
		case stateUnknown:
			note = "unknown"
			if st.checking {
				note = "checking…"
			}
		case stateDenied:
			note = "not permitted"
			if st.reason != "" {
				note += " (" + st.reason + ")"
			}
		}
		label := a.label
		if note != "" {
			label = pad(a.label, labelWidth)
		}
		plain := pad(a.key, keyWidth) + "  " + label
		if note != "" {
			plain += "   " + note
		}
		if i == c.cursor {
			cursorLine = len(lines)
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+plain, inner)))
			continue
		}
		switch st.state {
		case stateDenied:
			lines = append(lines, stateDot(dotBad)+" "+dimStyle.Render(truncate(plain, inner-2)))
		case stateUnknown:
			lines = append(lines, "  "+keyCell(a.key, keyWidth)+"  "+label+"   "+dimStyle.Render(note))
		default:
			lines = append(lines, "  "+keyCell(a.key, keyWidth)+"  "+a.label)
		}
	}
	// The legend is pinned under the list, so it shows however far it scrolls.
	return popupFrame{
		title:  "Commands — " + screenNames[c.screen],
		size:   popupLarge,
		lines:  lines,
		cursor: cursorLine,
		status: dotLegend(),
		hints:  []keyHint{{"Enter", "run"}, {"Esc", "close"}},
	}.render(base, width, height)
}

// keyCell renders a key column with each key in the accent style and the
// separators dim, padded to width columns. " | " separates alternatives for
// the same action ("Enter | → | l"); " / " pairs keys with a paired label
// ("Home / End" for "First / last").
func keyCell(keys string, width int) string {
	sep := " | "
	if !strings.Contains(keys, sep) && strings.Contains(keys, " / ") {
		sep = " / "
	}
	parts := strings.Split(keys, sep)
	for i, k := range parts {
		parts[i] = accentStyle.Render(k)
	}
	cell := strings.Join(parts, dimStyle.Render(sep))
	return cell + strings.Repeat(" ", max(0, width-ansi.StringWidth(keys)))
}

// errorDetailsAction opens the details of the error on screen.
var errorDetailsAction = action{"!", "!", "Error details", "Error", nil, capNone}

// addErrorDetails lists ! first while an error is on screen.
func (c *commandsPanel) addErrorDetails() {
	c.items = append([]action{errorDetailsAction}, c.items...)
	c.status = append([]actionStatus{statusOf(nil, "", "", errorDetailsAction)}, c.status...)
	c.cursor, _ = c.selectable()
}
