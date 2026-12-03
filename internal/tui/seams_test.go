package tui

import "strings"

// Test-only views of single panels and popups, drawn alone at the model's
// size (or a default) without the app around them.

func (m bucketsModel) viewAccess() string {
	width, height := m.size()
	return m.accessPanel(width).render(width, height)
}

func (m bucketsModel) viewTransferReview() string {
	width, height := m.size()
	return reviewPopup(m).frame(width, height).box(width, height)
}

func (m shareModel) View(width, height int) string {
	if m.stage == shareLink {
		return m.linkPage(width, height)
	}
	return m.frame(width, height).box(width, height)
}

func (m urlUploadModel) View() string {
	width := m.width
	if width <= 0 {
		width = 80
	}
	return m.frame(width, 24).box(width, 24)
}

// plainHints is the hints as plain "key label" text joined by " · ".
func plainHints(hints []keyHint) string {
	parts := make([]string, len(hints))
	for i, h := range hints {
		parts[i] = h.key + " " + h.label
	}
	return strings.Join(parts, " · ")
}
