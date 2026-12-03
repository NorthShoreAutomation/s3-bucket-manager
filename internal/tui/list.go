package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// filterScope is the list a filter narrows.
type filterScope uint8

const (
	filterNone    filterScope = iota // no filter
	filterBuckets                    // the bucket list
	filterFiles                      // the open folder
)

type browsePosition struct {
	key, filter string
	list        listState
}

func (m bucketsModel) ownsInput() bool {
	return m.inspecting() || m.filePanel != nil || m.uploadChooser || m.transferReview != nil || m.share != nil || m.filterActive || m.showFilePicker || m.urlUpload != nil || m.mode != bucketsList && m.mode != bucketDetail || m.mutation.running || m.transferSnap != nil || m.bulkDelete.running
}

func (m *bucketsModel) beginFilter() tea.Cmd {
	if m.filterScope == filterNone {
		switch m.mode {
		case bucketsList:
			m.filterScope = filterBuckets
		default:
			m.filterScope = filterFiles
		}
	}
	if m.filterScope == filterBuckets && m.fullBuckets == nil {
		m.fullBuckets = append([]bucketItem{}, m.items...)
	}
	if m.filterScope == filterFiles && m.fullBrowse == nil {
		m.fullBrowse = append(m.fullBrowse, m.browseItems...)
	}
	m.filterActive = true
	m.filterInput.Width = max(8, m.width-30)
	m.filterInput.Focus()
	return textinput.Blink
}

func (m *bucketsModel) applyFilter() {
	query := strings.ToLower(m.filterInput.Value())
	switch m.filterScope {
	case filterBuckets:
		m.items = nil
		for _, item := range m.fullBuckets {
			if strings.Contains(strings.ToLower(item.name), query) {
				m.items = append(m.items, item)
			}
		}
		m.list.offset = 0
		m.list.clamp(len(m.items), m.visibleRows())
	case filterFiles:
		m.browseItems = nil
		for _, item := range m.fullBrowse {
			if strings.Contains(strings.ToLower(item.Name), query) {
				m.browseItems = append(m.browseItems, item)
			}
		}
		m.browse.offset = 0
		m.browse.clamp(len(m.browseItems), m.browseVisibleRows())
		m.browseSelected = nil
	}
}

func (m bucketsModel) updateFilter(msg tea.KeyMsg) (bucketsModel, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.filterInput.SetValue("")
		m.applyFilter()
		m.filterActive = false
		m.filterInput.Blur()
		wasBuckets := m.filterScope == filterBuckets
		m.filterScope = filterNone
		if wasBuckets {
			// The whole list is back, scrolled to rows not checked yet.
			return m, m.checkBucketList()
		}
		return m, nil
	case "enter":
		m.filterActive = false
		m.filterInput.Blur()
		return m, nil
	case "up", "down", "pgup", "pgdown", "home", "end":
		if m.filterScope == filterBuckets {
			return m.updateList(msg)
		}
		return m.updateBrowse(msg)
	default:
		var cmd tea.Cmd
		m.filterInput, cmd = m.filterInput.Update(msg)
		m.applyFilter()
		if m.filterScope == filterBuckets {
			// The filter brings other buckets on screen; they are checked
			// once the typing pauses.
			return m, tea.Batch(cmd, m.scheduleFilterCheck())
		}
		return m, cmd
	}
}

func (m *bucketsModel) clearFilter() {
	if m.filterScope != filterNone {
		m.filterInput.SetValue("")
		m.applyFilter()
	}
	m.filterScope = filterNone
	m.filterActive = false
	m.filterInput.Blur()
}
