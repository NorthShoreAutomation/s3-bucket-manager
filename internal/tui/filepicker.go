package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/dcorbell/s3m/internal/progress"
)

type localFileItem struct {
	name    string
	isDir   bool
	size    int64
	modTime string
	// broken is a symbolic link whose target is missing or unreadable. It is
	// listed but can't be opened or selected.
	broken bool
	// special is a FIFO, device or socket, or a link to one. Opening it for
	// upload can block, so it is listed but can't be selected.
	special bool
}

type filePickerModel struct {
	path                                 string
	items, allItems                      []localFileItem
	cursor, offset, width, height        int
	err                                  error
	filter                               string
	filterActive, pathActive, showHidden bool
	pathInput                            textinput.Model
}

func newFilePicker() filePickerModel       { cwd, _ := os.Getwd(); return filePickerModel{path: cwd} }
func (fp filePickerModel) ownsInput() bool { return fp.filterActive || fp.pathActive }
func (fp filePickerModel) loadDir() filePickerModel {
	fp.items = nil
	fp.allItems = nil
	fp.cursor = 0
	fp.offset = 0
	entries, err := os.ReadDir(fp.path)
	if err != nil {
		fp.err = err
		return fp
	}
	for _, e := range entries {
		if !fp.showHidden && strings.HasPrefix(e.Name(), ".") {
			continue
		}
		info, infoErr := e.Info()
		if infoErr != nil {
			continue
		}
		item := localFileItem{name: e.Name(), isDir: e.IsDir(), size: info.Size()}
		if info.Mode()&os.ModeSymlink != 0 {
			// A link acts as its target: a folder opens, a file uploads.
			if target, statErr := os.Stat(filepath.Join(fp.path, e.Name())); statErr != nil {
				item.broken = true
			} else {
				info = target
				item.isDir, item.size = target.IsDir(), target.Size()
			}
		}
		item.special = !item.broken && !info.IsDir() && refusedFileMode(info.Mode())
		if !info.ModTime().IsZero() {
			item.modTime = info.ModTime().Format("2006-01-02 15:04")
		}
		fp.allItems = append(fp.allItems, item)
	}
	sort.Slice(fp.allItems, func(i, j int) bool {
		a, b := fp.allItems[i], fp.allItems[j]
		if a.isDir != b.isDir {
			return a.isDir
		}
		return strings.ToLower(a.name) < strings.ToLower(b.name)
	})
	fp.err = nil
	return fp.applyFilter()
}
func (fp filePickerModel) applyFilter() filePickerModel {
	fp.items = nil
	for _, item := range fp.allItems {
		if strings.Contains(strings.ToLower(item.name), strings.ToLower(fp.filter)) {
			fp.items = append(fp.items, item)
		}
	}
	fp.cursor = 0
	fp.offset = 0
	return fp
}

// visibleRows is how many entries fit in the picker's popup: its body less
// the path, the filter, the column header and its rule.
func (fp filePickerModel) visibleRows() int {
	width, height := bodySize(fp.width, fp.height)
	return max(1, bodyRows(popupLarge, width, height, false)-4)
}
func (fp filePickerModel) update(msg tea.KeyMsg) (filePickerModel, tea.Cmd, string) {
	if fp.pathActive {
		switch msg.String() {
		case "esc":
			fp.pathActive = false
			return fp, nil, ""
		case "enter":
			p := strings.TrimSpace(fp.pathInput.Value())
			if p != "" {
				p = expandHome(p)
				if !filepath.IsAbs(p) {
					p = filepath.Join(fp.path, p)
				}
				fp.path = filepath.Clean(p)
				fp.filter = ""
				fp = fp.loadDir()
			}
			fp.pathActive = false
			return fp, nil, ""
		}
		var cmd tea.Cmd
		fp.pathInput, cmd = fp.pathInput.Update(msg)
		return fp, cmd, ""
	}
	if fp.filterActive {
		switch msg.String() {
		case "esc":
			fp.filter = ""
			fp.filterActive = false
			fp = fp.applyFilter()
			return fp, nil, ""
		case "enter":
			fp.filterActive = false
			return fp, nil, ""
		case "backspace", "ctrl+h":
			r := []rune(fp.filter)
			if len(r) > 0 {
				fp.filter = string(r[:len(r)-1])
			}
			fp = fp.applyFilter()
			return fp, nil, ""
		case "up", "down":
		default:
			if msg.Type == tea.KeyRunes {
				fp.filter += string(msg.Runes)
				fp = fp.applyFilter()
			}
			return fp, nil, ""
		}
	}
	switch msg.String() {
	case "/":
		fp.filterActive = true
	case "p":
		fp.pathActive = true
		fp.pathInput = textinput.New()
		fp.pathInput.SetValue(fp.path)
		fp.pathInput.Focus()
		return fp, textinput.Blink, ""
	case ".":
		fp.showHidden = !fp.showHidden
		fp = fp.loadDir()
	case "up", "k", "down", "j", "pgup", "pgdown", "home", "end":
		fp.cursor, _ = listMove(msg.String(), fp.cursor, len(fp.items), fp.visibleRows(), true)
	case "left", "h":
		parent := filepath.Dir(fp.path)
		if parent != fp.path {
			fp.path = parent
			fp.filter = ""
			fp = fp.loadDir()
		}
	case "right", "l", "enter":
		if fp.cursor >= 0 && fp.cursor < len(fp.items) {
			item := fp.items[fp.cursor]
			if item.broken || item.special {
				break
			}
			if item.isDir {
				fp.path = filepath.Join(fp.path, item.name)
				fp.filter = ""
				fp = fp.loadDir()
			} else if msg.String() == "enter" {
				return fp, nil, filepath.Join(fp.path, item.name)
			}
		}
	}
	if fp.cursor < fp.offset {
		fp.offset = fp.cursor
	}
	if fp.cursor >= fp.offset+fp.visibleRows() {
		fp.offset = fp.cursor - fp.visibleRows() + 1
	}
	return fp, nil, ""
}

// lines is the picker's body at inner columns: where it is, the filter or
// path field, then the entries around the cursor.
func (fp filePickerModel) lines(inner int) []string {
	width := max(12, inner)
	lines := []string{dimStyle.Render(middleTruncate(clean("From "+fp.path), width))}
	if fp.pathActive {
		lines = append(lines, "Path: "+fp.pathInput.View())
	} else {
		lines = append(lines, fmt.Sprintf("Filter: %s  (%d of %d)", clean(fp.filter), len(fp.items), len(fp.allItems)))
	}
	if fp.err != nil {
		return append(lines, "", errorStyle.Render(truncate("Cannot read folder: "+errorLine(fp.err), width)))
	}
	if len(fp.items) == 0 {
		if fp.filter != "" {
			lines = append(lines, dimStyle.Render("No matching files. Escape clears the filter."))
		} else {
			lines = append(lines, dimStyle.Render("This folder has no visible files."))
		}
	}
	nameWidth := max(4, width-14)
	lines = append(lines, tableHeader("  "+pad("NAME", nameWidth)+"  "+padRight("SIZE", 10), width)...)
	cursor, offset := viewportBounds(fp.cursor, fp.offset, len(fp.items), fp.visibleRows())
	end := min(len(fp.items), offset+fp.visibleRows())
	for i := offset; i < end; i++ {
		item := fp.items[i]
		name := clean(item.name)
		size := progress.FormatBytes(item.size)
		if item.isDir {
			name += "/"
			size = "Folder"
		}
		if item.broken {
			size = "Broken"
		}
		if item.special {
			size = "Special"
		}
		row := pad(middleTruncate(name, nameWidth), nameWidth) + "  " + padRight(size, 10)
		if i == cursor {
			lines = append(lines, cursorRow(row, width))
		} else {
			lines = append(lines, "  "+rowStyle.Render(row))
		}
	}
	return lines
}

// hints are the picker's keys.
func (fp filePickerModel) hints() []keyHint {
	switch {
	case fp.pathActive:
		return []keyHint{{"Enter", "go"}, {"Esc", "cancel path"}}
	case fp.filterActive:
		return filterHints(true)
	case fp.err != nil:
		return []keyHint{{"p", "enter path"}, {"←", "parent"}, {"Esc", "cancel"}}
	}
	return []keyHint{{"Enter", "select/open"}, {"←", "parent"}, {"/", "filter"}, {"p", "path"}, {".", "hidden"}, {"Esc", "cancel"}}
}
