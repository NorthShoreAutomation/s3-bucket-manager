package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// popupBase is a full screen of styled text for a popup to sit over.
func popupBase(width, height int) string {
	lines := make([]string, height)
	for i := range lines {
		lines[i] = errorStyle.Render(pad(fmt.Sprintf("backdrop line %d", i), width))
	}
	return strings.Join(lines, "\n")
}

// boxBounds finds the popup in a plain render: its first and last rows and
// its width.
func boxBounds(t *testing.T, plain string) (top, bottom, width int) {
	t.Helper()
	top, bottom = -1, -1
	for i, line := range strings.Split(plain, "\n") {
		if strings.Contains(line, "╭─┤") {
			top = i
			start := strings.Index(line, "╭")
			width = ansi.StringWidth(line[start:]) - ansi.StringWidth(line[strings.Index(line, "╮")+len("╮"):])
		}
		if top >= 0 && bottom < 0 && strings.Contains(line, "╯") {
			bottom = i
		}
	}
	if top < 0 || bottom < 0 {
		t.Fatalf("no popup in:\n%s", plain)
	}
	return top, bottom, width
}

func TestPopupSizesFitEachTerminal(t *testing.T) {
	long := make([]string, 200)
	for i := range long {
		long[i] = fmt.Sprintf("row %d", i)
	}
	cases := []struct {
		width, height int
		size          popupSize
		lines         []string
		wantW, wantH  int
	}{
		{60, 12, popupSmall, []string{"one", "two", "three"}, 50, 5},
		{60, 12, popupMedium, long, 58, 9},
		{60, 12, popupLarge, nil, 58, 9},
		{100, 30, popupSmall, []string{"one", "two", "three"}, 50, 5},
		{100, 30, popupMedium, long, 72, 20},
		{100, 30, popupLarge, nil, 80, 23},
		{160, 45, popupSmall, long, 50, 42},
		{160, 45, popupMedium, long, 72, 30},
		{160, 45, popupLarge, nil, 128, 35},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%dx%d/size-%d", c.width, c.height, c.size), func(t *testing.T) {
			body := c.height - 1 // below the top bar
			f := popupFrame{title: "Popup", size: c.size, lines: c.lines, hints: []keyHint{{"Esc", "close"}}, cursor: -1}
			frame := f.render(popupBase(c.width, body), c.width, body)
			assertFixtureBounds(t, frame, c.width, body)
			plain := ansi.Strip(frame)
			if got := len(strings.Split(plain, "\n")); got != body {
				t.Fatalf("frame has %d lines, want %d", got, body)
			}
			top, bottom, w := boxBounds(t, plain)
			if w != c.wantW || bottom-top+1 != c.wantH {
				t.Fatalf("popup is %dx%d, want %dx%d:\n%s", w, bottom-top+1, c.wantW, c.wantH, plain)
			}
			// The screen behind stays visible around the popup.
			lines := strings.Split(plain, "\n")
			if !strings.Contains(lines[0], "backdrop line 0") || !strings.Contains(lines[body-1], "backdrop line") {
				t.Fatalf("backdrop hidden:\n%s", plain)
			}
		})
	}
}

func TestPopupDimsTheScreenBehindIt(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	width, height := 100, 29
	frame := popupFrame{title: "Popup", size: popupSmall, lines: []string{"hello"}, cursor: -1}.render(popupBase(width, height), width, height)
	on, _ := backdropCodes()
	if on == "" {
		t.Fatal("no faint sequence with colour forced")
	}
	lines := strings.Split(frame, "\n")
	for _, i := range []int{0, 1, height - 1} {
		line := lines[i]
		if !strings.HasPrefix(line, on) {
			t.Fatalf("backdrop line %d is not faint: %q", i, line)
		}
		for _, sgr := range sgrSequence.FindAllString(line, -1) {
			if sgr != on && sgr != "\x1b[0m" && sgr != "\x1b[m" {
				t.Fatalf("backdrop line %d keeps a colour %q: %q", i, sgr, line)
			}
		}
	}
	// The popup itself keeps its colours.
	if !strings.Contains(frame, borderStyle.Render("╭─")) {
		t.Fatal("popup border lost its colour")
	}
	// Dimming changes only the styling, never the text.
	plain := popupFrame{title: "Popup", size: popupSmall, lines: []string{"hello"}, cursor: -1}.render(ansi.Strip(popupBase(width, height)), width, height)
	if ansi.Strip(plain) != ansi.Strip(frame) {
		t.Fatal("dimming changed the text")
	}
}

func TestPopupBackdropKeepsUnsafeTextForTheBackstop(t *testing.T) {
	// Dimming removes only colour sequences; a raw escape that a screen
	// missed is left for safetext.Terminal, so it is caught, not hidden.
	got := dimBackdrop("a\x1b[2Jb")
	if !strings.Contains(got, "\x1b[2J") {
		t.Fatalf("dimming hid an unsafe sequence: %q", got)
	}
}

func TestPopupStepCounterInTheTopBorder(t *testing.T) {
	box := ansi.Strip(popupFrame{title: "New user", step: 2, steps: 4, size: popupMedium, lines: []string{"x"}, cursor: -1}.box(100, 29))
	top := strings.Split(box, "\n")[0]
	if !strings.Contains(top, "┤ New user · 2/4 ├") {
		t.Fatalf("top border = %q", top)
	}
	single := ansi.Strip(popupFrame{title: "Share link", size: popupMedium, lines: []string{"x"}, cursor: -1}.box(100, 29))
	if strings.Contains(strings.Split(single, "\n")[0], "/") {
		t.Fatalf("a one-step popup has no counter: %q", single)
	}
}

func TestPopupScrollsAndKeepsTheCursorVisible(t *testing.T) {
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("item-%02d", i)
	}
	box := ansi.Strip(popupFrame{title: "List", size: popupMedium, lines: lines, cursor: 45}.box(100, 29))
	if !strings.Contains(box, "item-45") || strings.Contains(box, "item-00") {
		t.Fatalf("cursor not in view:\n%s", box)
	}
	if !strings.Contains(strings.Split(box, "\n")[0], "of 60") {
		t.Fatalf("no scroll position in the border:\n%s", box)
	}
	box = ansi.Strip(popupFrame{title: "Text", size: popupMedium, lines: lines, offset: 10, cursor: -1}.box(100, 29))
	if !strings.Contains(box, "item-10") || strings.Contains(box, "item-09") {
		t.Fatalf("offset not applied:\n%s", box)
	}
	// An offset past the end shows the last page.
	box = ansi.Strip(popupFrame{title: "Text", size: popupMedium, lines: lines, offset: 999, cursor: -1}.box(100, 29))
	if !strings.Contains(box, "item-59") {
		t.Fatalf("offset not clamped:\n%s", box)
	}
}

func TestPopupToneColoursTheBorder(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	for tone, style := range map[popupTone]string{popupTask: borderStyle.Render("╭─"), popupError: noticeBorderStyle.Render("╭─"), popupWarn: warnBorderStyle.Render("╭─")} {
		box := popupFrame{title: "T", tone: tone, size: popupSmall, lines: []string{"x"}, cursor: -1}.box(100, 29)
		if !strings.HasPrefix(box, style) {
			t.Fatalf("tone %d border = %q", tone, box)
		}
	}
}

func TestWrapPathBreaksAfterSlashes(t *testing.T) {
	got := wrapPath("s3://demo-media-archive/clients/acme-second-client-001/2026-09-17_slt_v4.zip", 40)
	want := "s3://demo-media-archive/clients/\nacme-second-client-001/\n2026-09-17_slt_v4.zip"
	if got != want {
		t.Fatalf("wrapPath:\n%s\nwant:\n%s", got, want)
	}
	long := wrapPath("s3://b/"+strings.Repeat("x", 25), 10)
	for _, line := range strings.Split(long, "\n") {
		if ansi.StringWidth(line) > 10 {
			t.Fatalf("line wider than 10: %q", line)
		}
	}
	if strings.ReplaceAll(long, "\n", "") != "s3://b/"+strings.Repeat("x", 25) {
		t.Fatalf("wrapPath lost text: %q", long)
	}
}
