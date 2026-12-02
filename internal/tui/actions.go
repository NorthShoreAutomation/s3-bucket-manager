package tui

import (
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
// The capability record will later mark actions as not permitted or not
// checked yet; today every action is shown as available.
type action struct {
	key     string // key as shown
	press   string // key replayed when run, in tea.KeyMsg.String() form
	label   string
	group   string
	screens []screenID
}

func on(screens ...screenID) []screenID { return screens }

var (
	allScreens    = on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDDetails, screenIDUsers, screenIDUserAccess, screenIDUserKeys)
	listScreens   = on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDUsers, screenIDUserAccess, screenIDUserKeys)
	pagedScreens  = on(screenIDBuckets, screenIDFiles, screenIDUsers, screenIDUserAccess)
	bucketScreens = on(screenIDFiles, screenIDAccess, screenIDDetails)
)

// actionTable is every command, in priority order within its group.
// press "" marks a row that only explains a key (such as ↑/↓); Enter on it
// just closes the panel.
var actionTable = []action{
	// Bucket list
	{"Enter", "enter", "Open bucket", "Buckets", on(screenIDBuckets)},
	{"o", "o", "Open bucket by name", "Buckets", on(screenIDBuckets)},
	{"c", "c", "Create bucket", "Buckets", on(screenIDBuckets)},
	{"x", "x", "Delete bucket", "Buckets", on(screenIDBuckets)},

	// Files
	{"Enter", "enter", "Open folder or file panel", "Files", on(screenIDFiles)},
	{"d", "d", "Download", "Transfer", on(screenIDFiles)},
	{"u", "u", "Upload (this computer or URL)", "Transfer", on(screenIDFiles)},
	{"s", "s", "Share link", "Transfer", on(screenIDFiles)},
	{"n", "n", "New folder", "Organise", on(screenIDFiles)},
	{"x", "x", "Delete focused or selected", "Organise", on(screenIDFiles)},
	{"Space", " ", "Select", "Organise", on(screenIDFiles)},
	{"a", "a", "Select all shown or clear", "Organise", on(screenIDFiles)},
	{"i", "i", "Show full path", "Info", on(screenIDFiles)},

	// Access
	{"Enter/e", "e", "Review edit", "Access", on(screenIDAccess)},
	{"a", "a", "Add user", "Access", on(screenIDAccess)},
	{"x", "x", "Remove user", "Access", on(screenIDAccess)},

	// Users
	{"Enter", "enter", "Open bucket access", "Users", on(screenIDUsers)},
	{"c", "c", "Create user", "Users", on(screenIDUsers)},
	{"e", "e", "Review permission", "Users", on(screenIDUsers)},
	{"a", "a", "Assign bucket", "Users", on(screenIDUsers)},
	{"k", "k", "Access keys", "Users", on(screenIDUsers)},
	{"x", "x", "Delete user", "Users", on(screenIDUsers)},
	{"e", "e", "Edit permission", "Bucket access", on(screenIDUserAccess)},
	{"a", "a", "Add bucket", "Bucket access", on(screenIDUserAccess)},
	{"x", "x", "Remove access", "Bucket access", on(screenIDUserAccess)},
	{"k", "k", "Access keys", "Bucket access", on(screenIDUserAccess)},
	{"c", "c", "Create key", "Keys", on(screenIDUserKeys)},
	{"t", "t", "Toggle active / inactive", "Keys", on(screenIDUserKeys)},
	{"x", "x", "Delete inactive key", "Keys", on(screenIDUserKeys)},

	// Navigation: the generic keys, last on every screen.
	{"↑/↓", "", "Move", "Navigation", listScreens},
	{"PgUp/PgDn", "", "Page", "Navigation", pagedScreens},
	{"Enter/→", "enter", "Open", "Navigation", on(screenIDFiles, screenIDUsers)},
	{"←/Esc", "esc", "Back", "Navigation", on(screenIDFiles, screenIDAccess, screenIDDetails, screenIDUsers, screenIDUserAccess, screenIDUserKeys)},
	{"Tab", "tab", "Next view", "Navigation", bucketScreens},
	{"/", "/", "Filter", "Navigation", on(screenIDBuckets, screenIDFiles, screenIDUsers, screenIDUserAccess)},
	{"r", "r", "Refresh", "Navigation", allScreens},
	{"b", "b", "Buckets", "Navigation", on(screenIDUsers, screenIDUserAccess, screenIDUserKeys)},
	{"U", "U", "Managed users", "Navigation", on(screenIDBuckets, screenIDFiles, screenIDAccess, screenIDDetails)},
	{"q", "q", "Quit", "Navigation", allScreens},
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
	cursor int
}

func newCommandsPanel(s screenID) *commandsPanel {
	return &commandsPanel{screen: s, items: actionsFor(s)}
}

// update handles a key while the panel is open. It returns the action to
// run, if any, and whether the panel stays open.
func (c *commandsPanel) update(msg tea.KeyMsg) (run *action, open bool) {
	switch msg.String() {
	case "up", "k":
		c.cursor = max(0, c.cursor-1)
	case "down", "j":
		c.cursor = min(len(c.items)-1, c.cursor+1)
	case "home":
		c.cursor = 0
	case "end":
		c.cursor = len(c.items) - 1
	case "enter":
		if c.cursor >= 0 && c.cursor < len(c.items) && c.items[c.cursor].press != "" {
			a := c.items[c.cursor]
			return &a, false
		}
		return nil, false
	case "esc", "?", "q":
		return nil, false
	}
	return nil, true
}

// render draws the panel centred over base.
func (c commandsPanel) render(base string, width, height int) string {
	keyWidth := 0
	for _, a := range c.items {
		keyWidth = max(keyWidth, ansi.StringWidth(a.key))
	}
	dw := dialogWidth(width, 52)
	inner := innerWidth(dw)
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
		if i == c.cursor {
			cursorLine = len(lines)
			lines = append(lines, rowSelectedStyle.Render(pad("▸ "+pad(a.key, keyWidth)+"  "+a.label, inner)))
			continue
		}
		if a.group == "Navigation" {
			lines = append(lines, "  "+dimStyle.Render(pad(a.key, keyWidth)+"  "+a.label))
			continue
		}
		lines = append(lines, "  "+accentStyle.Render(pad(a.key, keyWidth))+"  "+a.label)
	}
	dh := min(height, len(lines)+2)
	rows := max(1, dh-2)
	start := 0
	if cursorLine >= rows {
		start = cursorLine - rows + 1
	}
	p := panel{
		tabs:  []string{"Commands — " + screenNames[c.screen]},
		lines: lines[start:],
		hints: []keyHint{{"Enter", "run"}, {"Esc", "close"}},
	}
	return overlay(base, p.render(dw, dh), width, height)
}
