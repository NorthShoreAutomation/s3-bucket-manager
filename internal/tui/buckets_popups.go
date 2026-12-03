package tui

import (
	"strings"

	"github.com/atotto/clipboard"
	bubprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/progress"
)

// bucketPopup is a popup over the open bucket: the file panel, the upload
// chooser, the path popup, the local file picker, an upload or download
// review, a share link or a URL upload. bucketsModel holds at most one;
// while it is open it gets every key, and messages first. It reports what
// the bucket screen should do through a result message.
type bucketPopup interface {
	// update applies msg. next is the popup to keep, or nil to close it.
	// result, if set, is a message for the bucket screen to handle at
	// once: one of the popup result messages, or msg itself when it is not
	// the popup's.
	update(msg tea.Msg, env popupEnv) (next bucketPopup, cmd tea.Cmd, result tea.Msg)
	// frame is the popup at the screen's size.
	frame(width, height int) popupFrame
	// textFocused reports whether a text field takes typed keys.
	textFocused() bool
	// details is the error ! opens. owns is false when the popup leaves
	// the screen's error as the visible one.
	details() (err error, owns bool)
}

// popupEnv is what a popup may use from the bucket screen.
type popupEnv struct {
	width, height int
	copy          func(string) error // the clipboard
}

// Popup results, handled by the bucket screen.
type (
	// browseKeyMsg is a Files key a popup passes on (d, s or x on the file
	// panel).
	browseKeyMsg struct{ key tea.KeyMsg }
	// uploadChosenMsg is the upload chooser's answer.
	uploadChosenMsg struct{ fromURL bool }
	// localFileChosenMsg is the file the picker chose to upload.
	localFileChosenMsg struct{ path string }
	// transferAcceptedMsg starts the transfer a review accepted.
	transferAcceptedMsg struct{ review *transferReview }
)

// updatePopup gives msg to the open popup. handled is false when the
// popup passed msg on, for the screen to handle as usual.
func (m bucketsModel) updatePopup(msg tea.Msg) (_ bucketsModel, _ tea.Cmd, handled bool) {
	if key, ok := msg.(tea.KeyMsg); ok && !m.mutation.running {
		if err, owns := m.popup.details(); owns && err != nil && isDetailsKey(key.String(), m.detailsKey()) {
			m.openErrorDetails(err)
			return m, nil, true
		}
	}
	next, cmd, result := m.popup.update(msg, popupEnv{width: m.width, height: m.height, copy: m.copy})
	m.popup = next
	var more tea.Cmd
	switch result := result.(type) {
	case nil:
	case browseKeyMsg:
		m, more = m.updateBrowse(result.key)
	case uploadChosenMsg:
		if result.fromURL {
			m, more = m.openURLUpload()
		} else {
			m = m.openLocalUpload()
		}
	case localFileChosenMsg:
		m, more = m.prepareLocalUpload(result.path)
	case transferAcceptedMsg:
		m, more = m.startReviewedTransfer(result.review)
	default:
		return m, cmd, false
	}
	return m, tea.Batch(cmd, more), true
}

// activeURLUpload is the open URL upload, or nil.
func (m bucketsModel) activeURLUpload() *urlUploadModel {
	u, _ := m.popup.(*urlUploadModel)
	return u
}

// --- File panel ---

// filePanel is the panel Enter opens on a file: its facts and path, with
// the file's actions.
type filePanel struct {
	item           awsClient.BrowseItem
	bucket, prefix string
	access         *sessionAccess // for the permitted hints
	note           string         // whether the path was copied
}

func (p *filePanel) update(msg tea.Msg, env popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return p, nil, msg
	}
	switch key.String() {
	case "esc", "left", "q":
		return nil, nil, nil
	case "d", "s", "x":
		return nil, nil, browseKeyMsg{key}
	case "i":
		p.note = "Path copied."
		if err := env.copy("s3://" + p.bucket + "/" + p.item.Key); err != nil {
			p.note = "Couldn't copy; the full path is shown above."
		}
	}
	return p, nil, nil
}

func (p *filePanel) frame(width, _ int) popupFrame {
	item := p.item
	inner := popupInner(popupMedium, width)
	facts := []kv{{"Type", "Folder"}}
	if !item.IsFolder {
		facts = []kv{{"Size", progress.FormatBytes(item.Size)}, {"Modified", fileModifiedText(item)}}
	}
	lines := append([]string{strongStyle.Render(middleTruncate(itemLabel(item), inner)), ""}, kvBlock(facts, inner)...)
	lines = append(lines, "", section("Path"), clean("s3://"+p.bucket+"/"+item.Key))
	if p.note != "" {
		lines = append(lines, "", dimStyle.Render(clean(p.note)))
	}
	copyPath, closePanel := gatedHint{keyHint{"i", "copy path"}, capNone}, gatedHint{keyHint{"Esc", "close"}, capNone}
	hints := []gatedHint{hintFor(screenIDFiles, "d"), hintFor(screenIDFiles, "s"), hintFor(screenIDFiles, "x"), copyPath, closePanel}
	if item.IsFolder {
		hints = []gatedHint{hintFor(screenIDFiles, "x"), copyPath, closePanel}
	}
	return popupFrame{title: "File", size: popupMedium, body: strings.Join(lines, "\n"), cursor: -1, fit: true,
		hints: permitted(hints, p.access, p.bucket, p.prefix), keepLast: true}
}

func (p *filePanel) textFocused() bool      { return false }
func (p *filePanel) details() (error, bool) { return nil, false }

// --- Upload chooser ---

// uploadChooser is the u dialog: from this computer (choice 0) or from a
// URL (choice 1).
type uploadChooser struct {
	choice      int
	destination string // s3://bucket/prefix
}

func (c *uploadChooser) update(msg tea.Msg, _ popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return c, nil, msg
	}
	switch key.String() {
	case "tab", "shift+tab":
		c.choice = 1 - c.choice
	case "up", "k", "down", "j", "home", "end", "pgup", "pgdown":
		c.choice, _ = listMove(key.String(), c.choice, 2, 1, true)
	case "enter", "right", "l":
		return nil, nil, uploadChosenMsg{fromURL: c.choice == 1}
	case "esc", "left", "h":
		return nil, nil, nil
	}
	return c, nil, nil
}

func (c *uploadChooser) frame(width, _ int) popupFrame {
	inner := popupInner(popupSmall, width)
	choices := []string{"From this computer", "From a URL"}
	lines := append([]string{dimStyle.Render(middleTruncate(clean("To "+c.destination), inner)), ""}, choiceLines(choices, c.choice, inner)...)
	return popupFrame{title: "Upload", size: popupSmall, body: strings.Join(lines, "\n"), cursor: -1, fit: true,
		hints: []keyHint{{"Tab", "switch"}, {"Enter", "choose"}, {"Esc", "cancel"}}, keepLast: true}
}

func (c *uploadChooser) textFocused() bool      { return false }
func (c *uploadChooser) details() (error, bool) { return nil, false }

// --- Path popup ---

// pathPopup is the i popup: an object's full s3:// path, with c to copy it.
type pathPopup struct {
	path   string // raw, for c to copy
	note   string // whether it was copied
	offset int
}

func (p *pathPopup) update(msg tea.Msg, env popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return p, nil, msg
	}
	switch key.String() {
	case "esc", "enter", "q":
		return nil, nil, nil
	case "c":
		p.note = "Path copied."
		if err := env.copy(p.path); err != nil {
			p.note = "Couldn't copy; select the path above."
		}
	case "up", "k", "pgup":
		p.offset = max(0, p.offset-1)
	case "down", "j", "pgdown":
		p.offset++
	}
	return p, nil, nil
}

func (p *pathPopup) frame(width, _ int) popupFrame {
	body := "Full object path\n" + wrapPath(clean(p.path), popupInner(popupMedium, width))
	if p.note != "" {
		body += "\n\n" + successStyle.Render(p.note)
	}
	return popupFrame{title: "Full path", size: popupMedium, body: body, hints: []keyHint{{"c", "copy"}, {"Esc", "close"}}, keepLast: true, offset: p.offset, cursor: -1}
}

func (p *pathPopup) textFocused() bool      { return false }
func (p *pathPopup) details() (error, bool) { return nil, true }

// --- Local file picker ---

// localPicker is the large popup that picks a local file to upload into
// destination (s3://bucket/prefix).
type localPicker struct {
	picker      filePickerModel
	destination string
}

func (p *localPicker) update(msg tea.Msg, env popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	key, ok := msg.(tea.KeyMsg)
	if !ok {
		return p, nil, msg
	}
	ownedInput := p.picker.ownsInput()
	p.picker.width, p.picker.height = env.width, env.height
	fp, cmd, selected := p.picker.update(key)
	p.picker = fp
	if key.String() == "esc" && !ownedInput {
		return nil, nil, nil
	}
	if selected != "" {
		return nil, nil, localFileChosenMsg{path: selected}
	}
	return p, cmd, nil
}

func (p *localPicker) frame(width, height int) popupFrame {
	fp := p.picker
	fp.width, fp.height = width, height
	return popupFrame{title: clean("Upload to " + p.destination), size: popupLarge,
		lines: fp.lines(popupInner(popupLarge, width)), hints: fp.hints(), keepLast: true, cursor: -1}
}

// textFocused is false even while the picker's filter or path field has
// focus, so "!" keeps naming the screen's details key there.
func (p *localPicker) textFocused() bool      { return false }
func (p *localPicker) details() (error, bool) { return nil, true }

// --- Share and URL upload ---

func (s *shareModel) update(msg tea.Msg, _ popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	switch msg.(type) {
	case tea.KeyMsg, sharePreparedMsg, shareGeneratedMsg:
		updated, cmd := s.Update(msg)
		return &updated, cmd, nil
	case shareClosedMsg:
		return nil, nil, nil
	}
	return s, nil, msg
}

func (s *shareModel) textFocused() bool      { return s.typing() }
func (s *shareModel) details() (error, bool) { return detailsOf(s.err), true }

func (u *urlUploadModel) update(msg tea.Msg, _ popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	switch msg.(type) {
	case tea.KeyMsg, urlUploadResolvedMsg, urlUploadResolveFailedMsg, transferTickMsg, spinner.TickMsg, bubprogress.FrameMsg:
		updated, cmd := u.Update(msg)
		return &updated, cmd, nil
	}
	// urlUploadDoneMsg and urlUploadErrMsg are the bucket screen's: it
	// closes the popup and reloads the folder.
	return u, nil, msg
}

func (u *urlUploadModel) textFocused() bool { return true }

func (u *urlUploadModel) details() (error, bool) {
	if u.phase == urlUploadPhaseInput {
		return detailsOf(u.inputErr), true
	}
	return nil, true
}

// openLocalUpload opens the local file picker for an upload.
func (m bucketsModel) openLocalUpload() bucketsModel {
	fp := newFilePicker()
	fp.width = m.width
	fp.height = m.height
	m.popup = &localPicker{picker: fp.loadDir(), destination: "s3://" + m.currentBucketName() + "/" + m.files.prefix}
	return m
}

// openURLUpload opens the upload-from-URL flow.
func (m bucketsModel) openURLUpload() (bucketsModel, tea.Cmd) {
	bucket := m.open.bucket
	um := newURLUpload(m.client, bucket.name, bucket.region, m.files.prefix)
	um.width = m.width
	m.popup = &um
	return m, um.Init()
}

// copy writes text to the clipboard (m.copyText in tests).
func (m bucketsModel) copy(text string) error {
	copyText := m.copyText
	if copyText == nil {
		copyText = clipboard.WriteAll
	}
	return copyText(text)
}
