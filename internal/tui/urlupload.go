package tui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	bubprogress "github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/httpcopy"
	"github.com/dcorbell/s3m/internal/progress"
)

// urlUploadPhase tracks which visual phase the URL upload modal is in.
type urlUploadPhase int

const (
	urlUploadPhaseInput    urlUploadPhase = iota // URL + key text inputs
	urlUploadPhaseProgress                       // spinner / progress bar
	urlUploadPhaseResolve
	urlUploadPhaseReview
)

// urlUploadDoneMsg is emitted when the upload completes successfully.
type urlUploadDoneMsg struct {
	ID    uint64
	Key   string
	Bytes int64
}

// urlUploadErrMsg is emitted on failure (including cancellation).
// The Err.Error() string contains "cancelled" when the user pressed Ctrl-C or Esc.
type urlUploadErrMsg struct {
	ID  uint64
	Err error
}

type urlUploadResolvedMsg struct {
	ID        uint64
	resolved  httpcopy.Resolved
	condition *string
	denial    string // non-empty when the destination could not be checked
}
type urlUploadResolveFailedMsg struct {
	ID  uint64
	err error
}

var urlUploadIDs atomic.Uint64

// urlUploadProgressTickMsg is emitted by the 4Hz ticker to pull the latest
// progress snapshot into the Bubble Tea update loop.
type urlUploadProgressTickMsg struct{}

// progressSnapshot holds the latest values written by the httpcopy goroutine
// and read by the TUI tick.  We store it behind an atomic.Pointer so no mutex
// is needed across the goroutine boundary.
type progressSnapshot struct {
	done  int64
	total int64  // -1 when unknown
	phase string // "resolving" | "uploading" | "done"
	key   string // derived S3 key (set once filename is known)
}

// sharedSnap is allocated on the heap so the goroutine and the value-copied
// model can both reference the same atomic slot.
type sharedSnap struct {
	ptr atomic.Pointer[progressSnapshot]
}

// urlUploadModel is a self-contained Bubble Tea sub-model for URL upload.
// The parent (bucketsModel) delegates Update and View to it while non-nil,
// and listens for urlUploadDoneMsg / urlUploadErrMsg to return to browsing.
type urlUploadModel struct {
	// configuration
	id         uint64
	resolved   httpcopy.Resolved
	condition  *string
	denial     string       // non-empty: destination unverifiable; upload uses If-None-Match: *
	overwrite  confirmField // the typed "yes" an existing destination needs
	inputError string
	inputErr   error // the failure behind inputError, for the details view
	cancelling bool
	aws        *awsClient.Client
	bucket     string
	region     string
	prefix     string // current S3 prefix (used to build the default key suffix)
	// httpClient is nil in use: httpcopy's client, which always refuses
	// private, loopback and link-local sources. Tests set it to reach
	// their loopback servers.
	httpClient *http.Client

	// UI state
	phase       urlUploadPhase
	urlInput    textinput.Model
	keyInput    textinput.Model
	activeInput int // 0 = URL, 1 = key

	// Progress phase
	spinner spinner.Model
	bar     bubprogress.Model
	cancel  context.CancelFunc
	snap    *sharedSnap // shared with the goroutine

	// Rate tracking (updated on each tick)
	lastDone    int64
	lastTime    time.Time
	currentRate float64

	// Cached last-seen snapshot for View()
	lastSnap *progressSnapshot

	width int
	// discard asks before Esc drops a typed URL or key.
	discard discardPrompt
}

// newURLUpload returns a configured urlUploadModel ready for Init / Update / View.
func newURLUpload(client *awsClient.Client, bucket, region, currentPrefix string) urlUploadModel {
	urlIn := textinput.New()
	urlIn.Placeholder = "Paste HTTPS or WeTransfer URL…"
	urlIn.CharLimit = 2048
	urlIn.Focus()

	keyIn := textinput.New()
	keyIn.Placeholder = "Key (blank = current prefix + filename)"
	keyIn.CharLimit = 1024

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorPrimary)

	bar := bubprogress.New(
		bubprogress.WithDefaultGradient(),
		bubprogress.WithoutPercentage(), // we render our own status line
	)
	bar.Width = 60

	return urlUploadModel{
		id:          urlUploadIDs.Add(1),
		aws:         client,
		bucket:      bucket,
		region:      region,
		prefix:      currentPrefix,
		phase:       urlUploadPhaseInput,
		urlInput:    urlIn,
		keyInput:    keyIn,
		activeInput: 0,
		spinner:     sp,
		bar:         bar,
	}
}

// Active reports remote work that must acknowledge cancellation before dismissal.
func (m urlUploadModel) Active() bool {
	return m.phase == urlUploadPhaseResolve || m.phase == urlUploadPhaseProgress
}

// Init starts the cursor blink for the URL input.
func (m urlUploadModel) Init() tea.Cmd {
	return textinput.Blink
}

// Update routes messages to the active phase handler.
func (m urlUploadModel) Update(msg tea.Msg) (urlUploadModel, tea.Cmd) {
	switch event := msg.(type) {
	case urlUploadResolvedMsg:
		if event.ID != m.id {
			return m, nil
		}
		if m.cancelling {
			return m, func() tea.Msg { return urlUploadErrMsg{ID: m.id, Err: fmt.Errorf("cancelled")} }
		}
		m.resolved = event.resolved
		m.condition = event.condition
		m.denial = event.denial
		m.phase = urlUploadPhaseReview
		m.cancel = nil
		if m.condition != nil {
			m.overwrite = newConfirmField()
			return m, m.overwrite.start()
		}
		return m, nil
	case urlUploadResolveFailedMsg:
		if event.ID != m.id {
			return m, nil
		}
		if m.cancelling {
			return m, func() tea.Msg { return urlUploadErrMsg{ID: m.id, Err: fmt.Errorf("cancelled")} }
		}
		m.phase = urlUploadPhaseInput
		m.inputError, m.inputErr = errorLine(event.err), event.err
		m.cancel = nil
		m.cancelling = false
		return m, textinput.Blink
	}
	switch m.phase {
	case urlUploadPhaseInput:
		return m.updateInput(msg)
	case urlUploadPhaseProgress:
		return m.updateProgress(msg)
	case urlUploadPhaseResolve:
		if key, ok := msg.(tea.KeyMsg); ok && (key.String() == "esc" || key.String() == "ctrl+c") {
			if m.cancel != nil {
				m.cancel()
			}
			m.cancelling = true
			return m, nil
		}
		if _, ok := msg.(spinner.TickMsg); ok {
			var cmd tea.Cmd
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}
	case urlUploadPhaseReview:
		if key, ok := msg.(tea.KeyMsg); ok && m.condition != nil && key.String() != "ctrl+c" && key.String() != "tab" {
			// Overwriting an existing object needs "yes"; Tab renames.
			result, cmd := overwriteSpec().handle(&m.overwrite, key)
			switch result {
			case confirmAccepted:
				return m.startUpload()
			case confirmCancelled:
				return m.backToInput()
			}
			return m, cmd
		}
		if key, ok := msg.(tea.KeyMsg); ok {
			switch key.String() {
			case "esc":
				// Back one step, to the URL with what was typed.
				return m.backToInput()
			case "ctrl+c":
				return m, func() tea.Msg { return urlUploadErrMsg{ID: m.id, Err: fmt.Errorf("cancelled")} }
			case "r", "tab":
				m.phase = urlUploadPhaseInput
				m.activeInput = 1
				m.keyInput.SetValue(m.resolved.Key)
				m.urlInput.Blur()
				m.keyInput.Focus()
				return m, textinput.Blink
			case "enter":
				if m.condition == nil {
					return m.startUpload()
				}
			}
		}
	}
	return m, nil
}

// backToInput returns from the review to the URL and key as typed.
func (m urlUploadModel) backToInput() (urlUploadModel, tea.Cmd) {
	m.phase = urlUploadPhaseInput
	m.condition, m.denial = nil, ""
	m.overwrite = newConfirmField()
	if m.activeInput == 0 {
		m.urlInput.Focus()
	} else {
		m.keyInput.Focus()
	}
	return m, textinput.Blink
}

func (m urlUploadModel) updateInput(msg tea.Msg) (urlUploadModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Esc closes; typed text asks first.
		if msg.String() != "ctrl+c" {
			dirty := m.urlInput.Value() != "" || m.keyInput.Value() != ""
			if handled, discard := m.discard.key(msg.String(), dirty); handled {
				if !discard {
					return m, nil
				}
				return m, func() tea.Msg {
					return urlUploadErrMsg{ID: m.id, Err: fmt.Errorf("cancelled")}
				}
			}
		}
		switch msg.String() {
		case "ctrl+c":
			return m, func() tea.Msg {
				return urlUploadErrMsg{ID: m.id, Err: fmt.Errorf("cancelled")}
			}

		case "tab":
			m.activeInput = 1 - m.activeInput
			if m.activeInput == 0 {
				m.urlInput.Focus()
				m.keyInput.Blur()
			} else {
				m.urlInput.Blur()
				m.keyInput.Focus()
			}
			return m, textinput.Blink

		case "enter":
			rawURL := strings.TrimSpace(m.urlInput.Value())
			if rawURL == "" {
				return m, nil // no URL yet - ignore
			}
			key := strings.TrimSpace(m.keyInput.Value())
			if key == "" {
				// Pass the current prefix so httpcopy appends the derived filename.
				key = m.prefix
			}

			ctx, cancel := context.WithCancel(context.Background())
			m.cancel = cancel
			m.phase = urlUploadPhaseResolve
			m.inputError, m.inputErr = "", nil
			m.cancelling = false
			uploader, bucket, region, id, httpClient := m.aws, m.bucket, m.region, m.id, m.httpClient
			return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
				defer cancel()
				resolved, err := httpcopy.Resolve(ctx, httpcopy.Options{URL: rawURL, Key: key, HTTPClient: httpClient})
				if err != nil {
					return urlUploadResolveFailedMsg{ID: id, err: err}
				}
				condition, err := uploader.ObjectWriteCondition(ctx, bucket, resolved.Key, region)
				if errors.Is(err, awsClient.ErrDestinationUnverifiable) {
					return urlUploadResolvedMsg{ID: id, resolved: resolved, denial: awsClient.Message(err)}
				}
				if err != nil {
					return urlUploadResolveFailedMsg{ID: id, err: err}
				}
				return urlUploadResolvedMsg{ID: id, resolved: resolved, condition: condition}
			})
		}
	}

	// Forward key/mouse events to the focused text input.
	var cmd tea.Cmd
	if m.activeInput == 0 {
		m.urlInput, cmd = m.urlInput.Update(msg)
	} else {
		m.keyInput, cmd = m.keyInput.Update(msg)
	}
	return m, cmd
}

// failed preserves editable inputs after a rejected or failed upload.
func (m urlUploadModel) failed(err error) urlUploadModel {
	m.phase = urlUploadPhaseInput
	m.inputError, m.inputErr = uploadFailureText(err, m.denial != ""), err
	m.denial = ""
	m.cancel = nil
	m.cancelling = false
	m.snap = nil
	m.lastSnap = nil
	if m.activeInput == 0 {
		m.urlInput.Focus()
		m.keyInput.Blur()
	} else {
		m.urlInput.Blur()
		m.keyInput.Focus()
	}
	return m
}

func (m urlUploadModel) startUpload() (urlUploadModel, tea.Cmd) {
	shared := &sharedSnap{}
	shared.ptr.Store(&progressSnapshot{phase: "uploading", total: m.resolved.BytesTotal, key: m.resolved.Key})
	m.snap = shared
	m.lastSnap = shared.ptr.Load()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.phase = urlUploadPhaseProgress
	m.lastTime = time.Now()
	m.cancelling = false
	uploader, bucket, region, id, resolved, condition, httpClient := m.aws, m.bucket, m.region, m.id, m.resolved, m.condition, m.httpClient
	run := func() tea.Msg {
		defer cancel()
		key, err := httpcopy.Run(ctx, uploader, httpcopy.Options{URL: resolved.URL, Bucket: bucket, Key: resolved.Key, Region: region, Conditional: true, Condition: condition, HTTPClient: httpClient, Progress: func(p httpcopy.Progress) {
			shared.ptr.Store(&progressSnapshot{done: p.BytesDone, total: p.BytesTotal, phase: p.Phase, key: p.Filename})
		}})
		if err != nil {
			if errors.Is(err, context.Canceled) && !strings.Contains(err.Error(), "cleanup failed") {
				err = fmt.Errorf("cancelled")
			}
			return urlUploadErrMsg{ID: id, Err: err}
		}
		snap := shared.ptr.Load()
		var bytes int64
		if snap != nil {
			bytes = snap.done
		}
		return urlUploadDoneMsg{ID: id, Key: key, Bytes: bytes}
	}
	return m, tea.Batch(m.spinner.Tick, run, tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return urlUploadProgressTickMsg{} }))
}

func (m urlUploadModel) updateProgress(msg tea.Msg) (urlUploadModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if msg.String() == "ctrl+c" || msg.String() == "esc" {
			m.cancelling = true
			if m.cancel != nil {
				m.cancel()
			}
			// The run goroutine will return urlUploadErrMsg with a context error.
			// We wrap it so the parent can detect "cancelled" in the message.
			return m, nil
		}

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case bubprogress.FrameMsg:
		model, cmd := m.bar.Update(msg)
		m.bar = model.(bubprogress.Model)
		return m, cmd

	case urlUploadProgressTickMsg:
		if m.snap == nil {
			return m, nil
		}
		snap := m.snap.ptr.Load()
		if snap != nil {
			now := time.Now()
			elapsed := now.Sub(m.lastTime).Seconds()
			delta := snap.done - m.lastDone
			if elapsed > 0.01 && delta > 0 {
				m.currentRate = float64(delta) / elapsed
			}
			m.lastDone = snap.done
			m.lastTime = now
			m.lastSnap = snap

			// Advance the progress bar when total is known.
			var barCmd tea.Cmd
			if snap.total > 0 {
				pct := float64(snap.done) / float64(snap.total)
				if pct > 1.0 {
					pct = 1.0
				}
				barCmd = m.bar.SetPercent(pct)
			}

			nextTick := tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
				return urlUploadProgressTickMsg{}
			})
			return m, tea.Batch(barCmd, nextTick)
		}

		nextTick := tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg {
			return urlUploadProgressTickMsg{}
		})
		return m, nextTick
	}

	return m, nil
}

// View is the URL upload popup on its own, for a body width x height.
func (m urlUploadModel) View() string {
	width := m.width
	if width <= 0 {
		width = 80
	}
	return m.frame(width, 24).box(width, 24)
}

// frame is the upload-from-URL popup: the URL, then the review of the
// destination, then the progress, all in one medium popup.
func (m urlUploadModel) frame(width, _ int) popupFrame {
	inner := popupInner(popupMedium, width)
	f := popupFrame{title: "Upload from URL", size: popupMedium, steps: 2, step: 1, keepLast: true, cursor: -1}
	var lines []string
	switch m.phase {
	case urlUploadPhaseInput:
		m.urlInput.Width = max(8, inner-4)
		m.keyInput.Width = max(8, inner-4)
		lines = append(lines, dimStyle.Render(middleTruncate(clean("To s3://"+m.bucket+"/"+m.prefix), inner)), "",
			"URL:", m.urlInput.View(), "", "File name or path (optional):", m.keyInput.View())
		if inputError := clean(m.inputError); inputError != "" {
			lines = append(lines, "")
			if m.inputErr != nil && isDenial(m.inputErr) {
				lines = append(lines, noticeLinesHint(noticeTitle, denialLines(m.inputErr, ""), inner, "ctrl+o")...)
			} else if m.inputErr != nil {
				lines = append(lines, errorStyle.Render(truncate(inputError, max(10, inner-15)))+detailsHint("ctrl+o"))
			} else {
				lines = append(lines, errorStyle.Render(truncate(inputError, inner)))
			}
		}
		f.hints = []keyHint{{"Enter", "review"}, {"Tab", "next field"}, {"Esc", "cancel"}}
	case urlUploadPhaseResolve:
		label := "Resolving source and checking destination..."
		if m.cancelling {
			label = "Cancelling..."
		}
		lines = []string{dimStyle.Render(middleTruncate(clean("To s3://"+m.bucket+"/"+m.prefix), inner)), "", m.spinner.View() + " " + label}
		f.hints = []keyHint{{"Esc", "cancel"}}
	case urlUploadPhaseReview:
		f.step = 2
		body := "From: " + clean(m.resolved.URL) + "\n  →  " + clean("s3://"+m.bucket+"/"+m.resolved.Key) + "\n"
		if m.resolved.BytesTotal >= 0 {
			body += "Size: " + formatSize(m.resolved.BytesTotal) + "\n"
		}
		switch {
		case m.condition != nil:
			body += "\n" + overwriteSpec().body(m.overwrite)
			f.hints = []keyHint{{"Enter", "overwrite"}, {"Tab", "rename"}, {"Esc", "back"}}
		case m.denial != "":
			body += "\n" + unverifiableNotice(m.denial)
			f.hints = []keyHint{{"Enter", "upload anyway"}, {"r", "rename"}, {"Esc", "back"}}
		default:
			f.hints = []keyHint{{"Enter", "upload"}, {"r", "rename"}, {"Esc", "back"}}
		}
		lines = strings.Split(wrapPopupText(body, inner), "\n")
	case urlUploadPhaseProgress:
		f.steps, f.title = 0, "Uploading from URL"
		if m.cancelling {
			f.title = "Cancelling…"
		}
		m.bar.Width = max(8, inner-2)
		phase, key := "resolving", ""
		if m.lastSnap != nil {
			phase, key = m.lastSnap.phase, m.lastSnap.key
		}
		lines = []string{dimStyle.Render(middleTruncate(clean("s3://"+m.bucket+"/"+key), inner)), ""}
		if phase == "resolving" {
			lines = append(lines, m.spinner.View()+" "+dimStyle.Render("Resolving URL…"))
		} else {
			lines = append(lines, m.bar.View())
			if m.lastSnap != nil {
				lines = append(lines, m.statusLine(m.lastSnap))
			}
		}
		f.hints = []keyHint{{"Esc", "cancel"}}
	}
	if m.discard.asking {
		f.status = m.discard.status()
		f.hints = discardHints
	}
	f.lines = lines
	return f
}

// statusLine renders a human-readable progress description.
// Format: "<done> / <total> (<pct>%) - <rate> - ETA <eta>"
// When total is unknown: "<done> - <rate>"
func (m urlUploadModel) statusLine(snap *progressSnapshot) string {
	done := formatSize(snap.done)
	rate := progress.FormatRate(m.currentRate)

	if snap.total <= 0 {
		return dimStyle.Render(fmt.Sprintf("%s - %s", done, rate))
	}

	pct := float64(snap.done) / float64(snap.total) * 100
	total := formatSize(snap.total)

	eta := ""
	rateVal := progress.ParseRateBytesPerSec(rate)
	if rateVal > 0 {
		remaining := float64(snap.total-snap.done) / rateVal
		eta = " - ETA " + progress.FormatDuration(time.Duration(remaining*float64(time.Second)))
	}

	return dimStyle.Render(fmt.Sprintf("%s / %s (%.0f%%) - %s%s", done, total, pct, rate, eta))
}
