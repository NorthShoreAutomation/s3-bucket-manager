package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// updateShowCreds handles a key on a new key's credentials.
func (m usersModel) updateShowCreds(msg tea.KeyMsg) (usersModel, tea.Cmd) {
	if !m.creds.editingPath && m.pageKey(&m.credsOffset, msg) {
		return m, nil
	}
	if m.creds.editingPath {
		// Esc stops editing; a path the user changed asks first.
		if handled, discard := m.creds.discard.key(msg.String(), strings.TrimSpace(m.creds.pathInput.Value()) != m.creds.savePath); handled {
			if discard {
				m.creds.editingPath = false
				m.creds.pathInput.SetValue(m.creds.savePath)
			}
			return m, nil
		}
		switch msg.String() {
		case "enter":
			path := strings.TrimSpace(m.creds.pathInput.Value())
			if path == "" {
				m.creds.saveErr = plainError("Enter a destination path.")
				return m, nil
			}
			if err := saveCredentialsAt(path, m.creds.username, m.creds.accessKeyID, m.creds.secretKey); err != nil {
				m.creds.saveErr = err
				return m, nil
			}
			m.creds.saved = true
			m.creds.savePath = path
			m.creds.saveErr = nil
			m.creds.editingPath = false
			m.creds.message = "Credentials saved."
			return m, nil
		default:
			var cmd tea.Cmd
			m.creds.pathInput, cmd = m.creds.pathInput.Update(msg)
			return m, cmd
		}
	}
	if m.creds.confirmExit {
		switch msg.String() {
		case "esc", "n":
			m.creds.confirmExit = false
		case "a":
			m.creds.captured = true
			return m.closeCredentials()
		}
		return m, nil
	}
	switch msg.String() {
	case "v":
		m.creds.revealed = !m.creds.revealed
	case "c":
		writer := m.creds.copyText
		if writer == nil {
			writer = newCredentials("", "", "").copyText
		}
		data := fmt.Sprintf("AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s", m.creds.accessKeyID, m.creds.secretKey)
		if err := writer(data); err != nil {
			m.creds.saveErr = reword("Copy failed: "+errorLine(err), err)
			m.creds.message = "The secret remains available. Press c to retry."
		} else {
			m.creds.saveErr = nil
			m.creds.message = copiedSecretNote + " Save the credentials before leaving."
		}
	case "s":
		if m.creds.pathInput.Value() == "" {
			m.creds = newCredentials(m.creds.username, m.creds.accessKeyID, m.creds.secretKey)
		}
		m.creds.editingPath = true
		m.creds.pathInput.Focus()
		return m, textinput.Blink
	case "a":
		m.creds.captured = true
	case "esc", "q":
		// Never closes by accident: Esc says what closing means.
		m.creds.warned = true
	case "enter", "ctrl+c":
		if m.creds.saved || m.creds.captured {
			return m.closeCredentials()
		}
		m.creds.confirmExit = true
	}
	return m, nil
}

// closeCredentials forgets the secret and goes back to where it was
// created, reloading it.
func (m usersModel) closeCredentials() (usersModel, tea.Cmd) {
	returnKeys := m.creds.returnKeys
	m.creds = credentialsModel{}
	if returnKeys {
		m.mode = usersKeys
		return m.loadKeys()
	}
	m.mode = usersList
	m.closeUser()
	return m.loadUsers()
}

// viewCredentials draws the new key's credentials as a popup over the
// screen it was created from. It closes only with Enter: Esc shows why.
func (m usersModel) viewCredentials() string {
	width, height := m.size()
	base := m
	base.mode = usersList
	if m.creds.returnKeys {
		base.mode = usersKeys
	}
	base.creds = credentialsModel{}
	return m.credentialsFrame().render(base.view(), width, height)
}

// credentialsFrame is the credentials popup, amber while a secret shows.
func (m usersModel) credentialsFrame() popupFrame {
	width, _ := m.size()
	inner := popupInner(popupMedium, width)
	secret := "********************************"
	if m.creds.revealed {
		secret = m.creds.secretKey
	}
	// Values wrap under their label rather than being cut short: without a
	// working clipboard the user reads the secret by eye.
	lines := kvBlock([]kv{{"User", clean(m.creds.username)}, {"Access key ID", clean(m.creds.accessKeyID)}, {"Secret", secret}}, inner, kvWrap)
	// Wrap, then style each line, so a wrapped line keeps the style.
	lines = append(lines, "")
	for _, line := range wrap("Save this secret now. It cannot be retrieved later.", inner) {
		lines = append(lines, warningStyle.Render(line))
	}
	if m.creds.returnKeys {
		lines = append(lines, wrap("Existing keys remain active. Update applications first.", inner)...)
	}
	if m.creds.note != "" {
		lines = append(append(lines, ""), wrap(clean(m.creds.note), inner)...)
	}
	lines = append(lines, errorLines(m.creds.saveErr, "", inner, m.detailsKey())...)
	if m.creds.message != "" {
		for _, line := range wrap(clean(m.creds.message), inner) {
			lines = append(lines, successStyle.Render(line))
		}
	}
	if m.creds.saved {
		lines = append(lines, wrap("Saved: "+clean(m.creds.savePath), inner)...)
	}
	f := popupFrame{title: "New credentials", size: popupMedium, tone: popupWarn, keepLast: true, cursor: -1, offset: m.credsOffset,
		hints: []keyHint{{"v", "reveal"}, {"c", "copy"}, {"s", "save"}, {"a", "captured"}, {"Enter", "done"}}}
	if m.creds.revealed {
		f.hints[0].label = "hide"
	}
	switch {
	case m.creds.confirmExit:
		lines = append(lines, "", warningStyle.Render(secretGoneWarning+" Leave without saving?"), "Confirm you captured the secret before leaving.")
		f.hints = []keyHint{{"a", "close, I saved it"}, {"Esc", "stay"}}
	case m.creds.editingPath:
		m.creds.pathInput.Width = max(8, inner-4)
		lines = append(lines, "", "Save to a new file (existing files stay unchanged):", m.creds.pathInput.View())
		f.hints = []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
		if m.creds.discard.asking {
			f.status = m.creds.discard.status()
			f.hints = discardHints
		}
	case !m.creds.saved:
		lines = append(lines, wrap("Save destination: "+clean(m.creds.savePath), inner)...)
	}
	if m.creds.warned && !m.creds.confirmExit && !m.creds.editingPath {
		f.status = warningStyle.Render(secretGoneWarning + " Press Enter to close.")
	}
	f.lines = lines
	return f
}
