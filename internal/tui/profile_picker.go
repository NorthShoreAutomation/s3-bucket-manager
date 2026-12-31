package tui

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	awsClient "github.com/dcorbell/s3m/internal/aws"
	"github.com/dcorbell/s3m/internal/safetext"
)

// PickProfile runs before the dashboard takes over the terminal. With no
// shared profiles, continue with the SDK's normal credential resolution.
// A cancelled picker returns proceed=false without starting a client.
func PickProfile(ctx context.Context, in io.Reader, out io.Writer, region string) (name string, proceed bool, err error) {
	choices, err := awsClient.StartupProfiles(ctx)
	if err != nil || len(choices) == 0 {
		return "", err == nil, err
	}
	if region != "" {
		for i := range choices {
			choices[i].Region = region
		}
	}

	path := configPath("last-profile")
	last, saved := readRegularFile(path, 128)
	// A saved empty name means automatic credentials. No file means first launch.
	if !saved {
		last = []byte(choices[0].Name)
	}
	p := newProfilePicker(choices, string(last))
	program := tea.NewProgram(p, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out), tea.WithAltScreen())
	if _, err := program.Run(); err != nil {
		return "", false, err
	}
	if !p.confirmed {
		return "", false, nil
	}
	// A read-only config directory should not prevent sign-in.
	if path != "" && (!saved || p.chosen != string(last)) {
		_ = writeConfigFile(path, []byte(p.chosen))
	}
	return p.chosen, true, nil
}

type profilePicker struct {
	choices       []awsClient.ProfileChoice
	list          listState
	width, height int
	chosen        string
	confirmed     bool
}

func newProfilePicker(choices []awsClient.ProfileChoice, last string) *profilePicker {
	p := &profilePicker{choices: choices}
	p.width, p.height = screenSize(0, 0)
	for i, choice := range choices {
		if choice.Name == last {
			p.list.cursor = i
			break
		}
	}
	return p
}

func (p *profilePicker) Init() tea.Cmd { return nil }

func (p *profilePicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = screenSize(msg.Width, msg.Height)
		p.list.clamp(len(p.choices), bodyRows(popupMedium, p.width, p.height, false))
	case tea.KeyMsg:
		switch msg.String() {
		case "esc", "q", "ctrl+c":
			return p, tea.Quit
		case "enter":
			p.chosen = p.choices[p.list.cursor].Name
			p.confirmed = true
			return p, tea.Quit
		default:
			p.list.move(msg.String(), len(p.choices), bodyRows(popupMedium, p.width, p.height, false))
		}
	}
	return p, nil
}

func (p *profilePicker) View() string {
	inner := popupInner(popupMedium, p.width)
	items := make([]string, len(p.choices))
	for i, choice := range p.choices {
		if choice.Name == "" {
			choice.Name = "Automatic (AWS credential chain)"
		}
		region := truncate(clean(choice.Region), inner/3)
		nameWidth := inner - 4 - ansi.StringWidth(region)
		items[i] = pad(middleTruncate(clean(choice.Name), nameWidth), nameWidth) + "  " + region
	}
	frame := popupFrame{
		title: "s3m · Select AWS profile", size: popupMedium, tone: popupAccent,
		lines: choiceLines(items, p.list.cursor, inner), cursor: p.list.cursor, offset: p.list.offset,
		hints: []keyHint{{"↑↓", "select"}, {"Enter", "connect"}, {"Esc", "quit"}}, keepLast: true,
	}
	return fitTerminal(safetext.Terminal(frame.render("", p.width, p.height)), p.width, p.height)
}
