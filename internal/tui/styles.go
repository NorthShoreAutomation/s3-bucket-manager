package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// --- Color Palette (Tokyo Night-inspired, boosted for readability) ---
var (
	colorPrimary    = lipgloss.AdaptiveColor{Light: "#2359a8", Dark: "#7aa2f7"} // bright blue
	colorText       = lipgloss.AdaptiveColor{Light: "#24334b", Dark: "#c8d0e8"} // primary text - high contrast
	colorMuted      = lipgloss.AdaptiveColor{Light: "#4c5870", Dark: "#a0aac4"} // labels, help bar - readable but not loud
	colorDim        = lipgloss.AdaptiveColor{Light: "#59647a", Dark: "#a0aac4"} // breadcrumb, zero counts - still visible
	colorBorder     = lipgloss.AdaptiveColor{Light: "#78849b", Dark: "#4a5478"} // separators, borders
	colorSelectBg   = lipgloss.AdaptiveColor{Light: "#2359a8", Dark: "#7aa2f7"} // selected row bg
	colorSelectFg   = lipgloss.AdaptiveColor{Light: "#ffffff", Dark: "#1a1b26"} // selected row text
	colorSuccess    = lipgloss.AdaptiveColor{Light: "#08754f", Dark: "#73daca"} // green for success messages
	colorDanger     = lipgloss.AdaptiveColor{Light: "#b12140", Dark: "#f7768e"} // red for errors
	colorWarningTxt = lipgloss.AdaptiveColor{Light: "#8a5900", Dark: "#e0af68"} // warning text / public indicator
)

// --- Styles ---
//
// Each look is defined once; a role that shares a look is an alias of it,
// so the role names stay at the call sites and the look changes in one
// place.
var (
	// The base looks.
	helpStyle      = lipgloss.NewStyle().Foreground(colorMuted)
	dimStyle       = lipgloss.NewStyle().Foreground(colorDim)
	rowStyle       = lipgloss.NewStyle().Foreground(colorText)
	strongStyle    = lipgloss.NewStyle().Foreground(colorText).Bold(true) // the single bold element of a row
	borderStyle    = lipgloss.NewStyle().Foreground(colorBorder)          // panel borders
	accentStyle    = lipgloss.NewStyle().Foreground(colorPrimary)         // keys, the cursor gutter, a call to action's border
	activeTabStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)
	successStyle   = lipgloss.NewStyle().Foreground(colorSuccess)
	dangerStyle    = lipgloss.NewStyle().Foreground(colorDanger)
	errorStyle     = lipgloss.NewStyle().Foreground(colorDanger).Bold(true)
	cautionStyle   = lipgloss.NewStyle().Foreground(colorWarningTxt)
	warningStyle   = lipgloss.NewStyle().Foreground(colorWarningTxt).Bold(true)

	rowSelectedStyle = lipgloss.NewStyle().Background(colorSelectBg).Foreground(colorSelectFg).Bold(true)
	// tableHeaderTextStyle is a table's column header: bold, no background,
	// over a dim rule (tableHeader).
	tableHeaderTextStyle = lipgloss.NewStyle().Bold(true)
	// markedRowStyle tints a row marked with Space, distinct from the cursor
	// row; without colour the ✓ and the bold name carry it.
	markedRowStyle = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#dde7f7", Dark: "#2a3350"})
	// keyCapStyle marks a key to press inside a call to action. Reverse
	// video keeps it visible without colour.
	keyCapStyle = activeTabStyle.Reverse(true)
	// backdropStyle is a dimmed backdrop line: faint, no colour.
	backdropStyle = lipgloss.NewStyle().Faint(true)

	// Roles that share a look.
	topBarBrandStyle  = activeTabStyle // "s3m" in the top bar
	markedNameStyle   = activeTabStyle // a marked row's name
	locationLastStyle = activeTabStyle // the current folder in the Files location line
	folderStyle       = accentStyle    // folder names in file listings
	sectionStyle      = dimStyle       // a small uppercase heading inside a panel
	// Permission notices are the one exception to "no boxes inside boxes":
	// a missing permission gets its own red box so it is never mistaken for
	// missing content.
	noticeBorderStyle = dangerStyle
	noticeTextStyle   = dangerStyle
	detailsKeyStyle   = errorStyle   // the details key in a notice or popup border
	warnBorderStyle   = cautionStyle // an amber popup's border
	// State dots: green for allowed or safe, red for not permitted, amber
	// for public (never the denial red).
	dotGoodStyle   = successStyle
	dotBadStyle    = dangerStyle
	dotPublicStyle = cautionStyle
)

// --- Helpers ---

func truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	return ansi.Truncate(s, maxLen, "…")
}

func pad(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = truncate(s, width)
	return s + strings.Repeat(" ", max(0, width-ansi.StringWidth(s)))
}

func padRight(s string, width int) string {
	if ansi.StringWidth(s) >= width {
		return s
	}
	return strings.Repeat(" ", width-ansi.StringWidth(s)) + s
}

func formatCount(n int64) string {
	if n == 0 {
		return "0"
	}
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	}
	return formatWithCommas(n)
}

func formatWithCommas(n int64) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var result []byte
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			result = append(result, ',')
		}
		result = append(result, byte(c))
	}
	return string(result)
}

func formatSize(bytes int64) string {
	if bytes == 0 {
		return "0 B"
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
		tb = 1024 * gb
	)
	switch {
	case bytes >= tb:
		return fmt.Sprintf("%.1f TB", float64(bytes)/float64(tb))
	case bytes >= gb:
		return fmt.Sprintf("%.1f GB", float64(bytes)/float64(gb))
	case bytes >= mb:
		return fmt.Sprintf("%.1f MB", float64(bytes)/float64(mb))
	case bytes >= kb:
		return fmt.Sprintf("%.1f KB", float64(bytes)/float64(kb))
	default:
		return fmt.Sprintf("%d B", bytes)
	}
}

// summaryStyle colours the top bar's access summary by tone.
func summaryStyle(t summaryTone) lipgloss.Style {
	switch t {
	case toneGood:
		return successStyle
	case toneReadOnly:
		return accentStyle
	case toneWarn:
		return cautionStyle
	}
	return dimStyle
}
