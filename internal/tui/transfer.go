package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/confirm"
	"github.com/dcorbell/s3m/internal/partsize"
	"github.com/dcorbell/s3m/internal/progress"
)

// transferReview is the popup that reviews an upload or a download before
// it starts: where from, where to, and an overwrite that needs yes.
type transferReview struct {
	id                       uint64
	client                   *awsClient.Client
	bucket                   bucketItem // the open bucket
	upload                   bool
	source, key, name        string
	path                     textinput.Model
	editing, checked, exists bool
	condition                *string
	err                      error
	// unverifiable is set when the credentials may not read the destination.
	// The upload then sends If-None-Match: * (nil condition), so S3 refuses
	// rather than overwrites an object that already exists.
	unverifiable bool
	denial       string // why the destination could not be checked
	// overwrite is the typed "yes" an existing destination needs.
	overwrite confirmField
	// size is the file's size, or -1 when unknown.
	size int64
	// suggested is the destination first offered; discard asks before Esc
	// drops a path the user changed.
	suggested string
	discard   discardPrompt
}

// overwriteSpec is the confirmation for replacing an existing destination,
// upload or download: it needs "yes".
func overwriteSpec() confirmSpec {
	return confirmSpec{tier: confirm.TypeYes, title: "Overwrite", action: "Overwrite",
		lines: []string{"Destination exists. Overwrite replaces its current content."}}
}

type transferCheckedMsg struct {
	id        uint64
	condition *string
	err       error
}

func (m bucketsModel) prepareLocalUpload(source string) (bucketsModel, tea.Cmd) {
	input := textinput.New()
	input.SetValue(m.files.prefix + filepath.Base(source))
	size := int64(-1)
	if info, err := os.Stat(source); err == nil && info.Mode().IsRegular() {
		size = info.Size()
	}
	r := &transferReview{id: newRequestID(), client: m.client, bucket: m.open.bucket, upload: true, source: source, key: input.Value(), name: filepath.Base(source), path: input, overwrite: newConfirmField(), size: size, suggested: input.Value()}
	r.fitPathField(m.width)
	m.popup = r
	return m, r.checkDestination()
}

// checkDestination reads whether the upload's destination exists.
func (r *transferReview) checkDestination() tea.Cmd {
	client, bucket, key, id := r.client, r.bucket, r.key, r.id
	return func() tea.Msg {
		condition, err := client.ObjectWriteCondition(context.Background(), bucket.name, key, bucket.region)
		return transferCheckedMsg{id: id, condition: condition, err: err}
	}
}

func (m bucketsModel) prepareDownload(item awsClient.BrowseItem) (bucketsModel, tea.Cmd) {
	// The suggested local name shows any control or direction characters
	// in the key as visible escapes, so the file cannot hide its real name.
	destination, err := filepath.Abs(clean(filepath.Base(item.Key)))
	if err != nil {
		m.errs.set(errTransfer, err)
		return m, nil
	}
	input := textinput.New()
	input.SetValue(destination)
	input.Focus()
	size := int64(-1)
	if !item.IsFolder && (item.Size > 0 || !item.LastModified.IsZero()) {
		size = item.Size
	}
	r := &transferReview{id: newRequestID(), client: m.client, bucket: m.open.bucket, key: item.Key, name: item.Name, path: input, editing: true, overwrite: newConfirmField(), size: size, suggested: destination}
	r.fitPathField(m.width)
	m.popup = r
	return m, textinput.Blink
}

func (r *transferReview) update(msg tea.Msg, env popupEnv) (bucketPopup, tea.Cmd, tea.Msg) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		r.fitPathField(env.width)
		return r.updateKey(msg)
	case transferCheckedMsg:
		if msg.id == r.id {
			r.applyCheck(msg)
		}
		return r, nil, nil
	}
	return r, nil, msg
}

// applyCheck records whether the upload's destination exists.
func (r *transferReview) applyCheck(msg transferCheckedMsg) {
	r.condition = msg.condition
	r.exists = msg.condition != nil
	r.unverifiable = errors.Is(msg.err, awsClient.ErrDestinationUnverifiable)
	r.denial = ""
	r.err = msg.err
	if r.unverifiable {
		r.condition, r.exists, r.err = nil, false, nil
		r.denial = awsMessage(msg.err)
	}
	r.checked = r.err == nil
	if r.checked && r.exists {
		r.overwrite.start()
	}
}

func (r *transferReview) updateKey(msg tea.KeyMsg) (bucketPopup, tea.Cmd, tea.Msg) {
	// Esc closes the review; a destination the user changed asks first.
	if handled, discard := r.discard.key(msg.String(), r.editing && r.path.Value() != r.suggested); handled {
		if discard {
			return nil, nil, nil
		}
		return r, nil, nil
	}
	if r.editing {
		if msg.String() == "enter" {
			if r.path.Value() == "" {
				r.err = fmt.Errorf("enter a destination")
				return r, nil, nil
			}
			r.editing = false
			r.path.Blur()
			r.err = nil
			if r.upload {
				r.key = r.path.Value()
				r.checked = false
				r.id = newRequestID()
				return r, r.checkDestination(), nil
			}
			info, err := os.Lstat(r.path.Value())
			r.exists = err == nil
			if err != nil && !os.IsNotExist(err) {
				r.err = err
				return r, nil, nil
			}
			if info != nil && !info.Mode().IsRegular() {
				r.err = fmt.Errorf("destination must be a regular file")
				return r, nil, nil
			}
			r.checked = true
			if r.exists {
				r.overwrite.start()
			}
			return r, nil, nil
		}
		var cmd tea.Cmd
		r.path, cmd = r.path.Update(msg)
		return r, cmd, nil
	}
	if r.checked && r.err == nil && r.exists {
		// Overwriting needs "yes"; Tab renames instead.
		if msg.String() == "tab" {
			r.editing = true
			r.overwrite.input.Blur()
			r.path.Focus()
			return r, textinput.Blink, nil
		}
		result, cmd := overwriteSpec().handle(&r.overwrite, msg)
		if result == confirmAccepted {
			return nil, nil, transferAcceptedMsg{r}
		}
		return r, cmd, nil
	}
	switch msg.String() {
	case "r":
		r.editing = true
		r.path.Focus()
		return r, textinput.Blink, nil
	case "enter":
		if !r.checked || r.err != nil || r.exists {
			return r, nil, nil
		}
		return nil, nil, transferAcceptedMsg{r}
	}
	return r, nil, nil
}

// startReviewedTransfer starts the transfer review accepted.
func (m bucketsModel) startReviewedTransfer(review *transferReview) (bucketsModel, tea.Cmd) {
	r := *review
	bucket := r.bucket
	snap := newProgressFeed(transferProgress{total: -1})
	ctx, id := m.transfer.start()
	m.transfer = transferRun{task: m.transfer.task, snap: snap, meter: newRateMeter(time.Now()), failedReview: &r, label: "Downloading " + r.name}
	m.errs.clear(errTransfer, errOther)
	if r.upload {
		m.transfer.label = "Uploading " + r.name
		m.transfer.meter = newUploadMeter(time.Now())
	}
	return m, tea.Batch(transferTick(id), withTask(id, func() taskResult {
		if r.upload {
			f, err := os.Open(r.source)
			if err != nil {
				return bucketErrorMsg{err: err, kind: errTransfer, bucket: bucket.name}
			}
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return bucketErrorMsg{err: err, kind: errTransfer, bucket: bucket.name}
			}
			snap.store(transferProgress{total: info.Size()})
			reader := progress.NewReader(f, func(done int64) { snap.store(transferProgress{done: done, total: info.Size()}) })
			if err := m.client.UploadStreamConditional(ctx, bucket.name, r.key, bucket.region, reader, partsize.Auto(info.Size()), 0, r.condition); err != nil {
				return bucketErrorMsg{err: err, kind: errTransfer, bucket: bucket.name}
			}
			return uploadDoneMsg{filename: r.key}
		}
		size, err := m.client.GetObjectSize(ctx, bucket.name, r.key, bucket.region)
		if err != nil {
			size = -1
		}
		snap.store(transferProgress{total: size})
		_, err = awsClient.WriteDownloadSafely(ctx, r.path.Value(), r.exists, func(w io.WriterAt) (int64, error) {
			writer := progress.NewWriterAt(w, func(done int64) { snap.store(transferProgress{done: done, total: size}) })
			return m.client.DownloadFile(ctx, bucket.name, r.key, bucket.region, writer, 0, 0)
		})
		if err != nil {
			return bucketErrorMsg{err: err, kind: errTransfer, bucket: bucket.name}
		}
		return downloadDoneMsg{filename: r.name, path: r.path.Value()}
	}))
}

// frame is the medium popup that reviews an upload or a download: source
// to destination, size, and an overwrite that needs yes.
func (r *transferReview) frame(width, _ int) popupFrame {
	inner := popupInner(popupMedium, width)
	bucket := r.bucket.name
	f := popupFrame{title: "Download file", size: popupMedium, keepLast: true, cursor: -1,
		hints: []keyHint{{"Enter", "review destination"}, {"Esc", "cancel"}}}
	if r.upload {
		f.title = "Upload file"
	}
	// A long path is shortened in the middle so it stays on one line and
	// keeps its file name. While editing, the field instead scrolls within
	// the row (see fitPathField), so the part being edited is never hidden.
	rows := r.rows()
	switch {
	case r.editing:
		rows[1].value = r.path.View()
	case r.upload:
		rows[1].value = clean("s3://" + bucket + "/" + r.key)
	default:
		rows[1].value = clean(r.path.Value())
	}
	body := strings.Join(kvBlock(rows, inner), "\n") + "\n"
	if r.err != nil {
		body += "\n" + strings.Join(errorLines(uploadFailure(r.err, r.unverifiable), "Use r to edit and retry.", inner, r.detailsKey()), "\n")
	} else if !r.editing && !r.checked {
		body += "\nChecking destination..."
	}
	if !r.editing && r.checked {
		f.hints = []keyHint{{"Enter", "transfer"}, {"r", "rename"}, {"Esc", "cancel"}}
		if r.exists {
			body += "\n" + overwriteSpec().body(r.overwrite)
			f.hints = []keyHint{{"Enter", "overwrite"}, {"Tab", "rename"}, {"Esc", "cancel"}}
		} else if r.unverifiable && r.err == nil {
			body += "\n" + unverifiableNotice(r.denial)
			f.hints = []keyHint{{"Enter", "upload anyway"}, {"r", "rename"}, {"Esc", "cancel"}}
		}
	}
	if r.discard.asking {
		f.status = r.discard.status()
		f.hints = discardHints
	}
	f.body = body
	return f
}

// rows are the review's rows, with the To value left empty.
func (r *transferReview) rows() []kv {
	bucket := r.bucket.name
	rows := []kv{{"From", clean("s3://" + bucket + "/" + r.key)}, {"To", ""}}
	if r.upload {
		rows[0].value = clean(r.source)
		if r.editing {
			rows = append(rows, kv{"In", clean("s3://" + bucket + "/")})
		}
	}
	if r.size >= 0 {
		rows = append(rows, kv{"Size", progress.FormatBytes(r.size)})
	}
	return rows
}

// fitPathField sizes the path field to the To row's room at the screen's
// width, prompt and end cursor included, so the textinput scrolls with
// its cursor instead of overflowing the row. It runs from Update: when the
// review opens, before each key and on resize.
func (r *transferReview) fitPathField(width int) {
	room := kvRoom(r.rows(), popupInner(popupMedium, width))
	if w := max(1, room-ansi.StringWidth(r.path.Prompt)-1); r.path.Width != w {
		r.path.Width = w
		// The textinput only scrolls when the cursor leaves its window, so
		// a window kept from a wider field would stay too wide. Rebuild it
		// from the end (moving there always scrolls), then bring the
		// cursor back, which scrolls left only if it is now out of view.
		pos := r.path.Position()
		r.path.CursorEnd()
		r.path.SetCursor(pos)
	}
}

// fitPathField fits the open review's path field to the screen (see
// transferReview.fitPathField), on resize.
func (m bucketsModel) fitPathField() {
	if r, ok := m.popup.(*transferReview); ok {
		r.fitPathField(m.width)
	}
}

// textFocused reports whether the path or the overwrite field takes keys.
func (r *transferReview) textFocused() bool {
	return r.editing || r.checked && r.err == nil && r.exists
}

func (r *transferReview) details() (error, bool) { return r.err, true }

// detailsKey opens the review error's details: "!", or ctrl+o while a
// field has focus.
func (r *transferReview) detailsKey() string {
	if r.textFocused() {
		return "ctrl+o"
	}
	return "!"
}

// unverifiableNotice explains an upload whose destination could not be checked.
func unverifiableNotice(denial string) string {
	return "Can't check whether the destination exists.\n" + clean(denial) + "\nUpload will fail rather than overwrite an existing object."
}

// uploadFailure is an upload failure as shown. When the destination was
// unverifiable, a failed precondition means If-None-Match found an object.
func uploadFailure(err error, unverifiable bool) error {
	if unverifiable && awsClient.Explain(err).Kind == awsClient.KindPrecondition {
		return reword("An object already exists at this key. Nothing was overwritten.", err)
	}
	return err
}

// transferRun is an upload or download on its way, with the popup that
// shows its progress. snap is non-nil while it is in flight.
type transferRun struct {
	task
	snap  *progressFeed
	label string // e.g. "Uploading photo.jpg"
	meter rateMeter
	// cancelAsk is set while the progress popup asks whether Esc should
	// cancel the transfer.
	cancelAsk bool
	// failedReview is the review that started it, reopened with the error
	// if it fails.
	failedReview *transferReview
}

// active reports whether a transfer is in flight.
func (t transferRun) active() bool { return t.snap != nil }

// end forgets the transfer once its result arrived.
func (t *transferRun) end() {
	t.finish()
	*t = transferRun{}
}

// updateKey handles a key while the transfer runs: Esc asks first and y
// cancels; ctrl+c cancels at once.
func (t *transferRun) updateKey(key string) {
	switch {
	case t.cancelAsk:
		t.cancelAsk = false
		if key != "y" && key != "Y" {
			return
		}
	case key == "esc":
		t.cancelAsk = true
		return
	case key != "ctrl+c":
		return
	}
	t.requestCancel()
}

// transferProgress is one reading of a transfer in flight.
type transferProgress struct {
	done  int64
	total int64 // -1 when unknown
	// URL uploads only: "resolving", "uploading" or "done", and the key
	// once the file name is known.
	phase, key string
	// URL uploads only: the part size the uploader reads before sending,
	// and whether the source has sent all its data.
	partSize   int64
	sourceDone bool
}

// progressFeed carries the latest reading from a transfer's goroutine to
// the model. Models are copied by value, so they share it by pointer.
type progressFeed struct {
	ptr atomic.Pointer[transferProgress]
}

func newProgressFeed(first transferProgress) *progressFeed {
	f := &progressFeed{}
	f.store(first)
	return f
}

func (f *progressFeed) store(p transferProgress) { f.ptr.Store(&p) }
func (f *progressFeed) load() *transferProgress  { return f.ptr.Load() }

// progressTickInterval is how often an in-flight transfer or URL upload
// redraws its progress. A var so tests need not wait for it.
var progressTickInterval = 250 * time.Millisecond

// transferTickMsg fires every progressTickInterval while a transfer or URL
// upload is in flight, to read its progress and redraw. id names the upload
// or transfer whose chain it belongs to, so a tick left from an earlier one
// stops.
type transferTickMsg struct{ id uint64 }

func transferTick(id uint64) tea.Cmd {
	return tea.Tick(progressTickInterval, func(time.Time) tea.Msg {
		return transferTickMsg{id: id}
	})
}

// stallAfter is how long a measured transfer may move no bytes before its
// pace shows "stalled" instead of its last speed and ETA.
const stallAfter = 3 * time.Second

// rateMeter measures a transfer's speed between ticks.
type rateMeter struct {
	lastDone int64
	lastTime time.Time
	lastMove time.Time // when bytes last moved
	rate     float64   // bytes per second; 0 until measured
	stalled  bool
	// upload counts bytes read, not sent: the uploader reads a whole part
	// before sending it, so a pause in progress is a part being sent, never
	// a stall. sending is true while progress pauses.
	upload, sending bool
	// partSize and sourceDone are set for an upload from a URL, whose
	// progress counts bytes read from the source. The uploader stops
	// reading only at a part boundary or once the source has ended, so a
	// pause anywhere else is the source not sending: sourceStalled after
	// stallAfter. 0 partSize means a pause is always sending.
	partSize                  int64
	sourceDone, sourceStalled bool
}

// newRateMeter is the meter for a download, whose progress is bytes
// received: one that stops moving is stalled.
func newRateMeter(now time.Time) rateMeter { return rateMeter{lastTime: now, lastMove: now} }

// newUploadMeter is the meter for an upload; see rateMeter.upload.
func newUploadMeter(now time.Time) rateMeter {
	r := newRateMeter(now)
	r.upload = true
	return r
}

// observe records done bytes at now. The rate keeps its last value through
// a short pause; after stallAfter with no bytes the transfer is stalled.
func (r *rateMeter) observe(done int64, now time.Time) {
	elapsed := now.Sub(r.lastTime).Seconds()
	if delta := done - r.lastDone; delta > 0 {
		if elapsed > 0.01 {
			r.rate = float64(delta) / elapsed
		}
		r.lastMove = now
	}
	quiet := r.rate > 0 && now.After(r.lastMove)
	long := quiet && now.Sub(r.lastMove) >= stallAfter
	midPart := r.partSize > 0 && !r.sourceDone && done%r.partSize != 0
	r.sending = r.upload && quiet && !midPart
	r.sourceStalled = r.upload && long && midPart
	r.stalled = !r.upload && long
	r.lastDone, r.lastTime = done, now
}

// observeSource is observe for an upload from a URL: p also carries the
// part size and whether the source has ended, which tell a stalled source
// from a part being sent.
func (r *rateMeter) observeSource(p transferProgress, now time.Time) {
	r.partSize, r.sourceDone = p.partSize, p.sourceDone
	r.observe(p.done, now)
}

// status is "<done> / <total> (<pct>%) - <rate> - ETA <eta>", or
// "<done> - <rate>" while the total is unknown: amounts and pace on one
// line, for the medium URL upload popup.
func (r rateMeter) status(p transferProgress) string {
	return r.amounts(p, true) + " - " + r.pace(p)
}

// amounts is "<done> / <total>", with " (<pct>%)" when withPct, or
// "<done>" while the total is unknown.
func (r rateMeter) amounts(p transferProgress, withPct bool) string {
	done := progress.FormatBytes(p.done)
	if p.total <= 0 {
		return done
	}
	if withPct {
		return fmt.Sprintf("%s / %s (%.0f%%)", done, progress.FormatBytes(p.total), float64(p.done)/float64(p.total)*100)
	}
	return done + " / " + progress.FormatBytes(p.total)
}

// pace is "<rate> - ETA <eta>"; the ETA appears once a rate is measured
// and the total is known. A stalled download's pace is "stalled"; an
// upload sending a part it has read is "sending…", not a frozen speed; a
// URL upload whose source stopped mid-part is "source stalled".
func (r rateMeter) pace(p transferProgress) string {
	switch {
	case r.stalled:
		return "stalled"
	case r.sourceStalled:
		return "source stalled"
	case r.sending:
		return "sending…"
	}
	rate := progress.FormatRate(r.rate)
	if p.total <= 0 || r.rate <= 0 {
		return rate
	}
	remaining := float64(p.total-p.done) / r.rate
	return rate + " - ETA " + progress.FormatDuration(time.Duration(remaining*float64(time.Second)))
}

// renderTransferProgress returns the multi-line progress block shown
// during an in-flight upload or download. Returns "" when no transfer
// is active.
func (m bucketsModel) renderTransferProgress() string {
	if m.transfer.snap == nil {
		return ""
	}
	snap := m.transfer.snap.load()
	if snap == nil {
		return ""
	}

	label := clean(m.transfer.label)
	// A btop-style meter; with an unknown total the meter stays empty.
	fraction := 0.0
	if snap.total > 0 {
		fraction = float64(snap.done) / float64(snap.total)
	}
	bar := meterBar(fraction, min(48, popupInner(popupSmall, m.width)-2))

	// Amounts and pace on two lines, so each fits the small popup at any
	// realistic size; the meter shows the percentage.
	amounts, pace := m.transfer.meter.amounts(*snap, false), m.transfer.meter.pace(*snap)

	return fmt.Sprintf("  %s\n  %s\n  %s\n  %s\n", label, bar, dimStyle.Render(amounts), dimStyle.Render(pace))
}

// transferProgressFrame is the small popup over the files while a
// transfer runs.
func (m bucketsModel) transferProgressFrame() popupFrame {
	title := "Downloading"
	if strings.HasPrefix(m.transfer.label, "Uploading") {
		title = "Uploading"
	}
	f := popupFrame{title: title, size: popupSmall, lines: strings.Split(strings.TrimRight(m.renderTransferProgress(), "\n"), "\n"), status: m.statusText(), cursor: -1, keepLast: true,
		hints: []keyHint{{"Esc", "cancel"}}}
	if m.transfer.cancelAsk {
		f.status = warningStyle.Render("Cancel the transfer? y/N")
		f.hints = []keyHint{{"y", "cancel transfer"}, {"n", "keep going"}}
	}
	return f
}

// updateTransferMsg handles the results and ticks of uploads, downloads and URL uploads.
func (m bucketsModel) updateTransferMsg(msg tea.Msg) (bucketsModel, tea.Cmd) {
	switch msg := msg.(type) {
	case downloadDoneMsg:
		if !m.transfer.current(msg.task) {
			return m, nil
		}
		m.transfer.end()
		m.errs.clear(errTransfer, errOther)
		m.loading = false
		m.setDetailMessage(fmt.Sprintf("Downloaded %s to %s", msg.filename, msg.path))
		m.bulkDelete.progress = ""
		return m, nil

	case uploadDoneMsg:
		if !m.transfer.current(msg.task) {
			return m, nil
		}
		m.transfer.end()
		m.errs.clear(errTransfer, errOther)
		m.loading = false
		m.setDetailMessage(fmt.Sprintf("Uploaded %s", msg.filename))
		m.bulkDelete.progress = ""
		// Reload the browse view to show the new file
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case urlUploadDoneMsg:
		if u := m.activeURLUpload(); u == nil || msg.ID != u.id {
			return m, nil
		}
		m.popup = nil
		m.setDetailMessage(fmt.Sprintf("Uploaded %s (%s)", msg.Key, progress.FormatBytes(msg.Bytes)))
		// Reload the browse view to show the new file
		cmd := tea.Batch(m.spinner.Tick, m.loadBrowse())
		return m, cmd

	case urlUploadErrMsg:
		u := m.activeURLUpload()
		if u == nil || msg.ID != u.id {
			return m, nil
		}
		if !errors.Is(msg.Err, errURLUploadCancelled) {
			updated := u.failed(msg.Err)
			m.popup = &updated
			return m, nil
		}
		m.popup = nil
		m.setDetailMessage("URL upload cancelled")
		return m, nil

	case transferTickMsg:
		if !m.transfer.active() || !m.transfer.current(msg.id) {
			return m, nil
		}
		if snap := m.transfer.snap.load(); snap != nil {
			m.transfer.meter.observe(snap.done, time.Now())
		}
		return m, transferTick(msg.id)
	}
	return m, nil
}
