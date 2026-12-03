package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// --- Color Palette (Tokyo Night-inspired, boosted for readability) ---
var (
	colorPageTitle  = lipgloss.AdaptiveColor{Light: "#172240", Dark: "#e0e6f5"} // near-white titles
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

// --- Shared Styles ---
var (
	screenTitleStyle = lipgloss.NewStyle().
				Bold(true).
				Foreground(colorPageTitle).
				PaddingLeft(1)

	breadcrumbStyle = lipgloss.NewStyle().
			Foreground(colorDim).
			PaddingLeft(1)

	helpStyle = lipgloss.NewStyle().
			Foreground(colorMuted)

	errorStyle = lipgloss.NewStyle().
			Foreground(colorDanger).
			Bold(true)

	successStyle = lipgloss.NewStyle().
			Foreground(colorSuccess)

	warningStyle = lipgloss.NewStyle().
			Foreground(colorWarningTxt).
			Bold(true)

	rowStyle = lipgloss.NewStyle().
			Foreground(colorText)

	rowSelectedStyle = lipgloss.NewStyle().
				Background(colorSelectBg).
				Foreground(colorSelectFg).
				Bold(true)

	dimStyle = lipgloss.NewStyle().
			Foreground(colorDim)

	// topBarBrandStyle is "s3m" in the top bar.
	topBarBrandStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)

	// tableHeaderTextStyle is a table's column header: bold, no background,
	// over a dim rule (tableHeader).
	tableHeaderTextStyle = lipgloss.NewStyle().Bold(true)

	// markedRowStyle tints a row marked with Space, distinct from the cursor
	// row; without colour the ✓ and the bold name carry it.
	markedRowStyle = lipgloss.NewStyle().Background(lipgloss.AdaptiveColor{Light: "#dde7f7", Dark: "#2a3350"})
	// markedNameStyle is a marked row's name.
	markedNameStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)

	// locationLastStyle is the current folder in the Files location line.
	locationLastStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)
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

func separator(width int) string {
	line := strings.Repeat("─", max(0, width))
	return lipgloss.NewStyle().Foreground(colorBorder).Render(line)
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

// --- Frame styles (btop-like panels) ---
var (
	// borderStyle draws panel borders.
	borderStyle = lipgloss.NewStyle().Foreground(colorBorder)
	// accentStyle marks keys, the active tab and the cursor gutter.
	accentStyle = lipgloss.NewStyle().Foreground(colorPrimary)
	// activeTabStyle is the highlighted panel title.
	activeTabStyle = lipgloss.NewStyle().Foreground(colorPrimary).Bold(true)
	// sectionStyle is a small dim uppercase heading inside a panel.
	sectionStyle = lipgloss.NewStyle().Foreground(colorDim)
	// folderStyle colours folder names in file listings.
	folderStyle = lipgloss.NewStyle().Foreground(colorPrimary)
	// strongStyle is the single bold element of a row (current folder, item name).
	strongStyle = lipgloss.NewStyle().Foreground(colorText).Bold(true)
	// State dots: green for allowed or safe, red for denied or public.
	dotGoodStyle = lipgloss.NewStyle().Foreground(colorSuccess)
	dotBadStyle  = lipgloss.NewStyle().Foreground(colorDanger)
	// dotPublicStyle marks public: amber, never the denial red.
	dotPublicStyle = lipgloss.NewStyle().Foreground(colorWarningTxt)
)

// summaryStyle colours the top bar's access summary by tone.
func summaryStyle(t summaryTone) lipgloss.Style {
	switch t {
	case toneGood:
		return lipgloss.NewStyle().Foreground(colorSuccess)
	case toneReadOnly:
		return lipgloss.NewStyle().Foreground(colorPrimary)
	case toneWarn:
		return lipgloss.NewStyle().Foreground(colorWarningTxt)
	}
	return dimStyle
}
