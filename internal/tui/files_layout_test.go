package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	awsClient "github.com/dcorbell/s3m/internal/aws"
)

// panelBody is the frame's panel rows (below the top bar and the panel's top
// border), without the side borders and their padding.
func panelBody(view string) []string {
	lines := strings.Split(ansi.Strip(view), "\n")
	var body []string
	for _, line := range lines[2 : len(lines)-1] {
		r := []rune(line)
		if len(r) >= 4 {
			line = string(r[2 : len(r)-2])
		}
		body = append(body, line)
	}
	return body
}

func TestFilesLocationLineIsPaddedAboveTheTable(t *testing.T) {
	a := layoutApp(100, 30)
	body := panelBody(a.View())
	if strings.TrimSpace(body[0]) != "" || strings.TrimSpace(body[2]) != "" {
		t.Fatalf("path not padded:\n%s", strings.Join(body[:6], "\n"))
	}
	// The path, the header and the rule start in the table's column.
	indent := len(body[3]) - len(strings.TrimLeft(body[3], " "))
	if indent == 0 || !strings.HasPrefix(body[3][indent:], "NAME") {
		t.Fatalf("header row = %q", body[3])
	}
	if strings.TrimSpace(body[1]) != "s3://demo-media-archive/clients/acme" || !strings.HasPrefix(body[1][indent:], "s3://") {
		t.Fatalf("path line = %q, not in the header's column %d", body[1], indent)
	}
	if rule := strings.TrimSpace(body[4]); rule == "" || strings.Trim(rule, "─") != "" || !strings.HasPrefix(body[4][indent:], "─") {
		t.Fatalf("no rule under the header in column %d: %q", indent, body[4])
	}
	// Small heights drop the padding first, then the blank row; never the
	// path, header or rule.
	for _, h := range []int{15, 13, 12} {
		a := layoutApp(100, h)
		body := panelBody(a.View())
		if !strings.Contains(body[0]+body[1], "s3://demo-media-archive") {
			t.Fatalf("height %d: path not at the top:\n%s", h, strings.Join(body, "\n"))
		}
		joined := strings.Join(body, "\n")
		if !strings.Contains(joined, "NAME") || !strings.Contains(joined, "────") {
			t.Fatalf("height %d lost the header or rule:\n%s", h, joined)
		}
	}
	if body := panelBody(layoutApp(100, 15).View()); strings.TrimSpace(body[0]) == "" {
		t.Fatal("height 15 kept the padding row")
	}
}

func TestDeepPathsKeepTheBucketAndLastSegment(t *testing.T) {
	for _, width := range []int{60, 100, 160} {
		a := layoutApp(width, 30)
		a.buckets.files.prefix = "clients/acme/projects/2026/quarterly-reconciliation-exports/final-deliverables/2026/"
		var path string
		for _, line := range panelBody(a.View()) {
			if strings.Contains(line, "s3://") {
				path, _, _ = strings.Cut(line, "│")
				path = strings.TrimSpace(path)
				break
			}
		}
		if !strings.HasPrefix(path, "s3://demo-media-archive/") || !strings.HasSuffix(path, "/2026") {
			t.Fatalf("at %d: %q", width, path)
		}
		if width < 160 && !strings.Contains(path, "/…/") {
			t.Fatalf("at %d the middle was not shortened: %q", width, path)
		}
		if ansi.StringWidth(path) > innerWidth(a.buckets.filesWidth())-4 {
			t.Fatalf("at %d the path overflows: %q", width, path)
		}
	}
	// At the bucket root the path is the bucket itself.
	m := newBucketsModel(nil)
	if got := ansi.Strip(m.locationLine("bucket-a", "", 80)); got != "s3://bucket-a" {
		t.Fatalf("root = %q", got)
	}
}

func TestLocationLineSanitisesAndStylesSegments(t *testing.T) {
	m := newBucketsModel(nil)
	got := m.locationLine("bucket-a", "evil\x1b[2J/next\x07/", 80)
	if strings.Contains(got, "\x1b[2J") || strings.Contains(got, "\x07") {
		t.Fatalf("raw control bytes in %q", got)
	}
	withColorProfile(t, termenv.TrueColor)
	styled := m.locationLine("bucket-a", "clients/acme/", 80)
	if !strings.Contains(styled, locationLastStyle.Render("acme")) || !strings.Contains(styled, dimStyle.Render("s3://")) {
		t.Fatalf("styles: %q", styled)
	}
	if strings.Contains(ansi.Strip(styled), "acme/") {
		t.Fatal("trailing slash kept")
	}
}

func TestEveryTableHeaderHasARule(t *testing.T) {
	for _, scene := range []string{"files", "buckets-list", "users-list", "user-access", "user-keys"} {
		a := sceneApp(t, scene, 100, 30)
		body := panelBody(a.View())
		found := false
		for i, line := range body[:len(body)-1] {
			if strings.Contains(line, "NAME") || strings.Contains(line, "BUCKET") || strings.Contains(line, "KEY ID") || strings.Contains(line, "USERNAME") {
				next := strings.TrimSpace(body[i+1])
				if next == "" || strings.Trim(next, "─") != "" {
					t.Fatalf("%s: no rule under %q:\n%s", scene, line, strings.Join(body, "\n"))
				}
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("%s: no table header:\n%s", scene, strings.Join(body, "\n"))
		}
	}
	lines := tableHeader("  NAME  SIZE", 30)
	if len(lines) != 2 || ansi.Strip(lines[1]) != "  "+strings.Repeat("─", 26) {
		t.Fatalf("tableHeader = %q", lines)
	}
}

func TestTheLastRowIsReachableAtSmallHeights(t *testing.T) {
	for _, h := range []int{12, 13, 16} {
		a := layoutApp(60, h)
		items := make([]awsClient.BrowseItem, 30)
		for i := range items {
			items[i] = awsClient.BrowseItem{Name: fmt.Sprintf("file-%02d.txt", i), Key: fmt.Sprintf("clients/acme/file-%02d.txt", i), Size: 1}
		}
		setBrowse(&a.buckets, items...)
		a.buckets.files.list.cursor = 0
		for i := 0; i < 29; i++ { // down wraps at the end
			step(&a, key("j"))
		}
		if !strings.Contains(ansi.Strip(a.View()), "file-29.txt") {
			t.Fatalf("height %d: last row not visible:\n%s", h, ansi.Strip(a.View()))
		}
	}
	// Users, at the smallest height.
	a := layoutApp(60, 12)
	a.screen = screenUsers
	a.users.list.loading = false
	for i := 0; i < 20; i++ {
		a.users.list.items = append(a.users.list.items, userItem{name: fmt.Sprintf("user-%02d", i)})
	}
	for i := 0; i < 19; i++ {
		step(&a, key("j"))
	}
	if !strings.Contains(ansi.Strip(a.View()), "user-19") {
		t.Fatalf("last user not visible:\n%s", ansi.Strip(a.View()))
	}
}

func TestMarkedRowsKeepTheColumnsAligned(t *testing.T) {
	for _, width := range []int{60, 100, 160} {
		for cursor := 0; cursor < 4; cursor++ {
			a := sceneApp(t, "files-marked", width, 30)
			a.buckets.files.list.cursor = cursor
			view := a.View()
			for _, line := range strings.Split(view, "\n") {
				if ansi.StringWidth(line) > width {
					t.Fatalf("at %d a row is %d wide: %q", width, ansi.StringWidth(line), ansi.Strip(line))
				}
			}
			body := panelBody(view)
			var header string
			var rows []string
			for i, line := range body {
				if strings.HasPrefix(strings.TrimSpace(line), "NAME") {
					header = line
					rows = body[i+2 : i+6]
					break
				}
			}
			if !strings.HasPrefix(header, "    NAME") {
				t.Fatalf("at %d header not behind the 4-cell gutter: %q", width, header)
			}
			sizeEnd := strings.Index(header, "SIZE") + len("SIZE")
			for i, row := range rows {
				r := []rune(row)
				gutter := string(r[:4])
				wantCursor, wantMark := i == cursor, i != 2
				if (strings.HasPrefix(gutter, "▸")) != wantCursor || (string(r[2]) == "✓") != wantMark {
					t.Fatalf("at %d cursor %d row %d gutter %q", width, cursor, i, gutter)
				}
				if r[4] == ' ' {
					t.Fatalf("at %d row %d name not at column 4: %q", width, i, row)
				}
				if sizeEnd > len(r) || r[sizeEnd-1] == ' ' {
					t.Fatalf("at %d row %d SIZE not right-aligned under the header:\n%s\n%s", width, i, header, row)
				}
				if width >= 100 {
					mod := strings.Index(header, "MODIFIED")
					if c := r[len([]rune(header[:mod]))]; c == ' ' {
						t.Fatalf("at %d row %d MODIFIED misaligned:\n%s\n%s", width, i, header, row)
					}
				}
			}
		}
	}
}

func TestMarkedRowsHaveTheirOwnTint(t *testing.T) {
	withColorProfile(t, termenv.TrueColor)
	if markedRowStyle.GetBackground() == rowSelectedStyle.GetBackground() {
		t.Fatal("marked and cursor rows share a background")
	}
	a := sceneApp(t, "files-marked", 100, 30)
	a.buckets.files.list.cursor = 1 // the zip: marked and under the cursor
	view := a.View()
	var cursorRow, markedRow string
	for _, line := range strings.Split(view, "\n") {
		plain := ansi.Strip(line)
		switch {
		case strings.Contains(plain, "▸ ✓"):
			cursorRow = line
		case strings.Contains(plain, "notes.txt"):
			markedRow = line
		}
	}
	if cursorRow == "" || markedRow == "" {
		t.Fatalf("rows not found:\n%s", ansi.Strip(view))
	}
	bg := func(s string) []string { return regexp.MustCompile(`48;2;\d+;\d+;\d+`).FindAllString(s, -1) }
	if len(bg(markedRow)) == 0 || len(bg(cursorRow)) == 0 {
		t.Fatalf("missing backgrounds: marked %q cursor %q", markedRow, cursorRow)
	}
	cursorBg := map[string]bool{}
	for _, c := range bg(cursorRow) {
		cursorBg[c] = true
	}
	for _, m := range bg(markedRow) {
		if cursorBg[m] {
			t.Fatalf("marked row background %q matches the cursor's", m)
		}
	}
	if !strings.Contains(ansi.Strip(view), "3 selected") || !strings.Contains(ansi.Strip(view), "x delete selected") || !strings.Contains(ansi.Strip(view), "Esc clear") {
		t.Fatalf("no selection hint:\n%s", ansi.Strip(view))
	}
}

func TestMarkedRowsInAscii(t *testing.T) {
	old := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.Ascii)
	defer lipgloss.SetColorProfile(old)
	a := sceneApp(t, "files-marked", 100, 30)
	a.buckets.files.list.cursor = 2
	view := a.View()
	if strings.Count(view, "✓") != 3 || strings.Contains(ansi.Strip(view), "●") {
		t.Fatalf("Ascii marks:\n%s", view)
	}
	if strings.Contains(view, "48;") {
		t.Fatal("Ascii mode drew a background")
	}
}

func TestEscClearsTheSelectionFirst(t *testing.T) {
	a := sceneApp(t, "files-marked", 100, 30)
	step(&a, key("esc"))
	if len(a.buckets.files.selected) != 0 || a.buckets.files.prefix != "clients/acme/" {
		t.Fatalf("Esc: selection %d, prefix %q", len(a.buckets.files.selected), a.buckets.files.prefix)
	}
}
