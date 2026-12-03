package tui

import (
	"errors"
	"strings"
	"time"

	"github.com/atotto/clipboard"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

type shareStage uint8

const (
	shareChoose shareStage = iota
	shareCustom
	shareReview
	sharePreparing
	shareShorter
	shareGenerating
	shareResult
	shareLink
)

type sharePreparedMsg struct {
	request uint64
	plan    *awsClient.PresignedDownloadPlan
	err     error
}

type shareGeneratedMsg struct {
	request uint64
	result  awsClient.PresignedDownload
	err     error
}

type shareClosedMsg struct{}

// shareModel owns the temporary-link dialog and every key typed inside it.
type shareModel struct {
	client      *awsClient.Client
	bucket      string
	key         string
	region      string
	stage       shareStage
	active      bool
	choice      int
	duration    time.Duration
	customInput textinput.Model
	plan        *awsClient.PresignedDownloadPlan
	result      awsClient.PresignedDownload
	copyText    func(string) error
	copyStatus  string
	err         error // the failure or refusal shown above the body
	bodyOffset  int
	linkOffset  int
	// downloadDenied is set when these credentials are known not to be
	// permitted to download here: a link they sign would not work.
	downloadDenied bool
	// request is the prepare or generate call on its way.
	request task
	// discard asks before Esc drops a typed custom duration.
	discard discardPrompt
}

func newShare(client *awsClient.Client, bucket, key, region string) shareModel {
	input := textinput.New()
	input.Placeholder = "30m, 2h, or 3d"
	input.CharLimit = 24
	return shareModel{
		client: client, bucket: bucket, key: key, region: region,
		stage: shareChoose, active: true, duration: time.Hour,
		customInput: input, copyText: clipboard.WriteAll,
	}
}

func (m shareModel) Init() tea.Cmd { return nil }

func (m shareModel) OwnsInput() bool { return m.active }

func (m shareModel) Update(msg tea.Msg) (shareModel, tea.Cmd) {
	if !m.active {
		return m, nil
	}
	switch typed := msg.(type) {
	case sharePreparedMsg:
		if !m.request.current(typed.request) || m.stage != sharePreparing {
			return m, nil
		}
		m.request.finish()
		if typed.err != nil {
			m.err = typed.err
			m.stage = shareReview
			return m, nil
		}
		if typed.plan == nil {
			m.err = plainError("Could not prepare the download link. Try again.")
			m.stage = shareReview
			return m, nil
		}
		m.plan = typed.plan
		if typed.plan.NeedsShorterDuration {
			m.stage = shareShorter
			return m, nil
		}
		return m.beginGenerate(false)
	case shareGeneratedMsg:
		if !m.request.current(typed.request) || m.stage != shareGenerating {
			return m, nil
		}
		m.request.finish()
		if typed.err != nil {
			if errors.Is(typed.err, awsClient.ErrPresignedDurationNeedsConfirmation) {
				return m.beginPrepare()
			}
			m.err = typed.err
			m.stage = shareReview
			return m, nil
		}
		m.result = typed.result
		m.plan = nil
		m.stage = shareResult
		m.copyLink()
		return m, nil
	case tea.KeyMsg:
		return m.updateKey(typed)
	default:
		return m, nil
	}
}

func (m shareModel) updateKey(key tea.KeyMsg) (shareModel, tea.Cmd) {
	pressed := key.String()
	if pressed == "ctrl+c" || pressed == "esc" && m.stage != shareLink && m.stage != shareCustom && m.stage != shareReview {
		return m.close()
	}
	switch m.stage {
	case shareChoose:
		switch pressed {
		case "up", "k", "down", "j", "home", "end", "pgup", "pgdown":
			m.choice, _ = listMove(pressed, m.choice, 4, 4, true)
		case "enter", "right", "l":
			switch m.choice {
			case 0:
				m.duration = time.Hour
			case 1:
				m.duration = 24 * time.Hour
			case 2:
				m.duration = awsClient.MaxPresignedDuration
			case 3:
				m.stage = shareCustom
				m.customInput.Focus()
				return m, textinput.Blink
			}
			m.stage = shareReview
			m.err = nil
		}
	case shareCustom:
		if handled, discard := m.discard.key(pressed, m.customInput.Value() != ""); handled {
			if discard {
				m.customInput.Blur()
				m.customInput.SetValue("")
				m.stage = shareChoose
				m.err = nil
			}
			return m, nil
		}
		switch pressed {
		case "enter":
			duration, err := awsClient.ParsePresignedDuration(m.customInput.Value())
			if err != nil {
				m.err = plainError(errorLine(err))
				return m, nil
			}
			m.customInput.Blur()
			m.duration = duration
			m.stage = shareReview
			m.err = nil
		default:
			var cmd tea.Cmd
			m.customInput, cmd = m.customInput.Update(key)
			return m, cmd
		}
	case shareReview:
		switch pressed {
		case "esc", "left":
			m.stage = shareChoose
			m.err = nil
			m.bodyOffset = 0
		case "enter", "g":
			return m.beginPrepare()
		default:
			m.scrollBody(pressed)
		}
	case shareShorter:
		switch pressed {
		case "enter", "y":
			return m.beginGenerate(true)
		case "n", "esc", "left":
			return m.close()
		default:
			m.scrollBody(pressed)
		}
	case shareResult:
		switch pressed {
		case "c":
			m.copyLink()
		case "s", "enter":
			m.stage = shareLink
			m.linkOffset = 0
		case "d":
			m.result = awsClient.PresignedDownload{}
			m.copyStatus = ""
			m.stage = shareChoose
			m.bodyOffset = 0
			m.err = plainError("A new link does not revoke the previous link.")
		case "g":
			m.result = awsClient.PresignedDownload{}
			m.copyStatus = ""
			return m.beginPrepare()
		default:
			m.scrollBody(pressed)
		}
	case shareLink:
		switch pressed {
		case "esc", "left":
			m.stage = shareResult
		case "up", "k":
			m.linkOffset = max(0, m.linkOffset-1)
		case "down", "j":
			m.linkOffset++
		case "pgup":
			m.linkOffset = max(0, m.linkOffset-10)
		case "pgdown":
			m.linkOffset += 10
		case "c":
			m.copyLink()
		}
	}
	return m, nil
}

func (m *shareModel) scrollBody(pressed string) {
	switch pressed {
	case "up", "k":
		m.bodyOffset = max(0, m.bodyOffset-1)
	case "down", "j":
		m.bodyOffset++
	case "pgup":
		m.bodyOffset = max(0, m.bodyOffset-10)
	case "pgdown":
		m.bodyOffset += 10
	}
}

func (m shareModel) beginPrepare() (shareModel, tea.Cmd) {
	ctx, request := m.request.start()
	m.stage = sharePreparing
	m.plan = nil
	m.err = nil
	m.bodyOffset = 0
	client, bucket, key, region, duration := m.client, m.bucket, m.key, m.region, m.duration
	return m, func() tea.Msg {
		plan, err := client.PreparePresignedDownload(ctx, bucket, key, region, duration)
		return sharePreparedMsg{request: request, plan: plan, err: err}
	}
}

func (m shareModel) beginGenerate(acceptShorter bool) (shareModel, tea.Cmd) {
	ctx, request := m.request.start()
	m.stage = shareGenerating
	m.bodyOffset = 0
	client, plan := m.client, m.plan
	return m, func() tea.Msg {
		result, err := client.GeneratePresignedDownload(ctx, plan, acceptShorter)
		return shareGeneratedMsg{request: request, result: result, err: err}
	}
}

func (m *shareModel) copyLink() {
	if m.result.URL == "" {
		return
	}
	if time.Now().After(m.result.ExpiresAt) {
		m.copyStatus = "Link expired. Generate a new link."
		return
	}
	copyText := m.copyText
	if copyText == nil {
		copyText = clipboard.WriteAll
	}
	if err := copyText(m.result.URL); err != nil {
		m.copyStatus = "Copy failed: " + sentence(errorLine(err)) + " Use Show link for manual copy."
		return
	}
	// The link works for anyone until it expires.
	m.copyStatus = copiedSecretNote
}

func (m shareModel) close() (shareModel, tea.Cmd) {
	m.request.finish() // a result still on its way is dropped
	m.active = false
	m.plan = nil
	m.result = awsClient.PresignedDownload{}
	m.copyStatus = ""
	m.err = nil
	m.bodyOffset = 0
	m.customInput.SetValue("")
	return m, func() tea.Msg { return shareClosedMsg{} }
}

// frame is the share popup: the expiry choice, the review, then the link
// with c to copy.
func (m shareModel) frame(width, height int) popupFrame {
	inner := popupInner(popupMedium, width)
	path := wrapPath(clean("s3://"+m.bucket+"/"+m.key), inner)
	copyStatus := clean(m.copyStatus)
	f := popupFrame{title: "Share link", size: popupMedium, keepLast: true, cursor: -1}
	var body string
	var choices []string // the durations to pick from, under the body
	switch m.stage {
	case shareChoose:
		choices = choiceLines([]string{"1 hour", "24 hours", "7 days", "Custom"}, m.choice, inner)
		body = "File:\n" + path + "\n\nChoose how long the link should work:"
		f.hints = []keyHint{{"↑/↓", "choose"}, {"Enter", "review"}, {"Esc", "cancel"}}
	case shareCustom:
		body = "File:\n" + path + "\n\nDuration: " + m.customInput.View() + "\nUse a whole number of minutes, hours, or days. Range: 1m to 7d."
		f.hints = []keyHint{{"Enter", "review"}, {"Esc", "duration choices"}}
	case shareReview:
		body = "File:\n" + path + "\nDuration: " + describeShareDuration(m.duration) + "\n\nGenerate and copy a temporary download link?\nAnyone with the link may download while it works.\nExisting public access stays as it is."
		f.hints = []keyHint{{"Enter", "generate and copy"}, {"↑/↓", "scroll"}, {"Esc", "duration choices"}}
		f.offset = m.bodyOffset
	case sharePreparing:
		body = "File:\n" + path + "\n\nChecking signing credentials and session lifetime..."
		f.hints = []keyHint{{"Esc", "cancel and close"}}
	case shareShorter:
		body = "File:\n" + path + "\nRequested: " + describeShareDuration(m.duration) + "\nAvailable session time: " + describeShareDuration(m.plan.AvailableDuration) + "\nCredential expiry: " + formatShareTime(m.plan.KnownCredentialExpiry) + "\n\nUse available session time or cancel?"
		f.hints = []keyHint{{"Enter", "use available session time"}, {"↑/↓", "scroll"}, {"Esc", "cancel"}}
		f.offset = m.bodyOffset
	case shareGenerating:
		body = "File:\n" + path + "\n\nGenerating a temporary download link..."
		f.hints = []keyHint{{"Esc", "cancel and close"}}
	case shareResult:
		body = "File:\n" + path + "\nLink lifetime: " + describeShareDuration(m.result.EffectiveDuration) + "\nEnds no later than: " + formatShareTime(m.result.ExpiresAt) + "\n\n" + copyStatus
		if m.result.SessionExpiryUnknown {
			body += "\nThe session token may expire sooner."
		}
		body += "\nPermissions, policies, or credential changes may end access sooner."
		body += "\nExisting public access can keep the file reachable separately."
		if time.Now().After(m.result.ExpiresAt) {
			body += "\nLink expired. Generate a new link."
		}
		f.hints = []keyHint{{"c", "copy again"}, {"s", "show link"}, {"d", "new duration"}, {"g", "generate new"}, {"Esc", "close"}}
		f.offset = m.bodyOffset
	}
	if m.downloadDenied && m.stage != shareLink {
		body = warningStyle.Render(shareDeniedWarning) + "\n\n" + body
	}
	if m.err != nil {
		body = strings.Join(errorLines(m.err, "", inner, m.detailsKey()), "\n") + "\n\n" + body
	}
	if m.discard.asking {
		f.status = m.discard.status()
		f.hints = discardHints
	}
	f.lines = wrap(body, inner)
	if choices != nil {
		// Keep the chosen duration in view on a short terminal.
		f.cursor = len(f.lines) + m.choice
		f.lines = append(f.lines, choices...)
	}
	return f
}

// linkPage is the full-link stage, the fallback when c cannot reach a
// clipboard (SSH, a headless host). It is deliberately not a popup: the
// link wraps at the full width with no side borders, padding or dimmed
// backdrop beside it, so a mouse selection of its lines copies only the
// link. The keys stay pinned to the last line.
func (m shareModel) linkPage(width, height int) string {
	width, height = screenSize(width, height)
	var lines []string
	if m.err != nil {
		lines = append(append(lines, errorLines(m.err, "", width, m.detailsKey())...), "")
	}
	lines = append(lines, activeTabStyle.Render(truncate("Temporary download link", width)),
		dimStyle.Render(truncate("Join wrapped lines when copying manually.", width)), "")
	lines = append(lines, strings.Split(ansi.Hardwrap(clean(m.result.URL), width, false), "\n")...)
	if status := clean(m.copyStatus); status != "" {
		lines = append(append(lines, ""), wrap(status, width)...)
	}
	rows := max(1, height-1)
	offset := max(0, min(m.linkOffset, len(lines)-rows))
	lines = lines[offset:]
	if len(lines) > rows {
		lines = lines[:rows]
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	hints := fitHints([]keyHint{{"c", "copy"}, {"↑/↓", "scroll"}, {"Esc", "back"}}, width, true)
	return fitTerminal(strings.Join(lines, "\n")+"\n"+panel{}.renderHints(hints), width, height)
}

func describeShareDuration(duration time.Duration) string {
	if duration%(24*time.Hour) == 0 {
		return plural(duration/(24*time.Hour), "day")
	}
	if duration%time.Hour == 0 {
		return plural(duration/time.Hour, "hour")
	}
	if duration%time.Minute == 0 {
		return plural(duration/time.Minute, "minute")
	}
	return duration.String()
}

func formatShareTime(value time.Time) string {
	return value.Local().Format("2006-01-02 15:04:05 MST")
}

// shareDeniedWarning is shown when the credentials are known not to be
// permitted to download the file.
const shareDeniedWarning = "These credentials can't download here, so a link they sign won't work."

// typing reports whether the share dialog's text field has focus.
func (m *shareModel) typing() bool { return m.stage == shareCustom }

// detailsKey opens the share error's details: "!", or ctrl+o while typing.
func (m *shareModel) detailsKey() string {
	if m.typing() {
		return "ctrl+o"
	}
	return "!"
}
