package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// fileBrowser is the Files tab of the open bucket: the folder it shows,
// what is listed there, the cursor and the selection.
type fileBrowser struct {
	prefix   string                 // the folder shown; empty is the root
	items    []awsClient.BrowseItem // folders and files shown, after the filter
	full     []awsClient.BrowseItem // everything listed in the folder
	list     listState              // cursor and scroll
	selected map[string]bool        // keys selected in this folder
	// parentPositions is where the cursor and filter were in each folder
	// left for a subfolder, to restore on the way back.
	parentPositions map[string]browsePosition
	// pendingKey is the key to put the cursor on once the folder loads.
	pendingKey string
	// load is the latest listing; a zero value drops every result.
	load latest
}

// goTo shows prefix, empty until its listing loads.
func (f *fileBrowser) goTo(prefix string) {
	f.prefix = prefix
	f.selected = nil
	f.items = nil
	f.full = nil
	f.list = listState{}
}

// toggleSelected selects or unselects the item under the cursor.
func (f *fileBrowser) toggleSelected() {
	if f.list.cursor >= len(f.items) {
		return
	}
	if f.selected == nil {
		f.selected = make(map[string]bool)
	}
	key := f.items[f.list.cursor].Key
	if f.selected[key] {
		delete(f.selected, key)
	} else {
		f.selected[key] = true
	}
}

// toggleAll clears the selection, or selects everything listed if none.
func (f *fileBrowser) toggleAll() {
	if len(f.selected) > 0 {
		f.selected = nil
		return
	}
	f.selected = make(map[string]bool, len(f.items))
	for _, item := range f.items {
		f.selected[item.Key] = true
	}
}

// browseLoaded shows a folder listing, keeping the cursor on the same key
// (or the one to return to) and what is still selected.
func (m bucketsModel) browseLoaded(msg browseLoadedMsg) (bucketsModel, tea.Cmd) {
	if msg.bucket != "" && (msg.bucket != m.currentBucketName() || msg.prefix != m.files.prefix) || !m.files.load.current(msg.request) {
		return m, nil
	}
	focus := m.files.pendingKey
	if focus == "" && m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) {
		focus = m.files.items[m.files.list.cursor].Key
	}
	selection := m.files.selected
	// Folders first, each group in listing order.
	sort.SliceStable(msg.items, func(i, j int) bool { return msg.items[i].IsFolder && !msg.items[j].IsFolder })
	m.files.full = append([]awsClient.BrowseItem{}, msg.items...)
	m.files.items = msg.items
	if m.filterScope == filterFiles {
		m.applyFilter()
	}
	m.files.selected = make(map[string]bool)
	for i, item := range m.files.items {
		if item.Key == focus {
			m.files.list.cursor = i
		}
		if selection[item.Key] {
			m.files.selected[item.Key] = true
		}
	}
	m.loading = false
	m.errs.clear(errBrowse)
	m.files.pendingKey = ""
	m.files.list.clamp(len(m.files.items), m.browseVisibleRows())
	bucket := m.currentItem()
	cmd := tea.Batch(m.probeFolder(bucket, m.files.prefix, msg.items), m.rememberOpened(bucket))
	return m, cmd
}

func (m *bucketsModel) loadBrowse() tea.Cmd {
	bucket := m.open.bucket
	prefix := m.files.prefix
	request, client := m.files.load.next(), m.client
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
	if m.transfer.active() {
		m.transfer.updateKey(msg.String())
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
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) {
			m.popup = &pathPopup{path: "s3://" + m.currentBucketName() + "/" + m.files.items[m.files.list.cursor].Key}
		}
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		rows := m.browseVisibleRows()
		m.files.list.move(msg.String(), len(m.files.items), rows)
		cmd := m.scheduleFocusCheck()
		return m, cmd
	case "enter", "right", "l":
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) && m.files.items[m.files.list.cursor].IsFolder {
			if m.files.parentPositions == nil {
				m.files.parentPositions = make(map[string]browsePosition)
			}
			m.files.parentPositions[m.files.prefix] = browsePosition{key: m.files.items[m.files.list.cursor].Key, filter: m.filterInput.Value(), list: m.files.list}
			prefix := m.files.items[m.files.list.cursor].Key
			m.clearFilter()
			m.errs.clear(filesMutationKinds...)
			m.files.goTo(prefix)
			m.loading = true
			cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
			return m, cmd
		}
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) && msg.String() == "enter" {
			m.popup = &filePanel{item: m.files.items[m.files.list.cursor], bucket: m.currentBucketName(), prefix: m.files.prefix, access: m.access}
		}
	case "left", "h", "esc":
		if msg.String() == "esc" && len(m.files.selected) > 0 {
			// Esc clears the selection before it leaves the folder.
			m.files.selected = nil
			return m, nil
		}
		if m.files.prefix == "" {
			return m.leaveBucket()
		}
		m.clearFilter()
		m.errs.clear(filesMutationKinds...)
		m.files.selected = nil
		trimmed := strings.TrimSuffix(m.files.prefix, "/")
		parent := ""
		if slash := strings.LastIndex(trimmed, "/"); slash >= 0 {
			parent = trimmed[:slash+1]
		}
		m.files.prefix = parent
		m.files.items = nil
		m.files.full = nil
		m.loading = true
		position := m.files.parentPositions[parent]
		m.files.pendingKey = position.key
		m.files.list = position.list
		if position.filter != "" {
			m.filterScope = filterFiles
			m.filterInput.SetValue(position.filter)
		}
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd
	case " ":
		m.files.toggleSelected()
	case "a":
		m.files.toggleAll()
	case "x":
		if m.files.list.cursor < len(m.files.items) {
			if len(m.files.selected) > 0 {
				return m, m.askDeleteSelection()
			}
			item := m.files.items[m.files.list.cursor]
			if item.IsFolder {
				return m.countFolder(item)
			}
			return m, m.askDeleteFile(item)
		}
	case "d":
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) && !m.files.items[m.files.list.cursor].IsFolder {
			return m.prepareDownload(m.files.items[m.files.list.cursor])
		}
	case "s":
		if m.files.list.cursor >= 0 && m.files.list.cursor < len(m.files.items) && !m.files.items[m.files.list.cursor].IsFolder {
			bucket := m.open.bucket
			share := newShare(m.client, bucket.name, m.files.items[m.files.list.cursor].Key, bucket.region)
			if m.access.lookup(bucket.name, m.files.prefix, capDownload).state == stateDenied {
				share.downloadDenied = true
			}
			m.popup = &share
			return m, share.Init()
		}
	case "n":
		// Create a new folder at the current browse prefix
		m.mode = bucketDetailAddFolder
		m.prefixInput.SetValue("")
		m.prefixInput.Focus()
		return m, textinput.Blink
	case "u":
		m.popup = &uploadChooser{destination: "s3://" + m.currentBucketName() + "/" + m.files.prefix}
		return m, nil
	case "r":
		m.loading = true
		m.access.forgetProbe(m.currentBucketName(), m.files.prefix)
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd
	}
	return m, nil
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
		newKey := m.files.prefix + raw + "/"
		// Reject duplicates within the current view
		entries := m.files.full
		if entries == nil {
			entries = m.files.items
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
		bucket := m.open.bucket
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

// updateFilesMsg handles what is loaded or changed for the Files tab.
func (m bucketsModel) updateFilesMsg(msg tea.Msg) (bucketsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case browseLoadedMsg:
		return m.browseLoaded(msg)

	case browseFolderCreatedMsg:
		if !m.mutation.current(msg.task) {
			return m, nil
		}
		m.mutation.finish()
		m.errs.clear(errFolder)
		m.clearFilter()
		m.message = msg.message
		m.setDetailMessage(msg.message)
		m.files.goTo(msg.prefix)
		m.mode = bucketDetail
		m.loading = true
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case folderCountedMsg:
		if m.mode != bucketDetail || msg.bucket.name != m.currentBucketName() || msg.prefix != m.files.prefix || !m.files.load.current(msg.request) {
			return m, nil
		}
		m.loading = false
		m.errs.clear(errFolderCount)
		return m, m.askDeleteFolder(folderDeletePlan{bucket: msg.bucket, key: msg.key, count: msg.count, public: msg.isPublic, known: msg.publicKnown})

	case folderFocusMsg:
		return m, m.focusCheck(msg)
	}
	return m, nil
}
