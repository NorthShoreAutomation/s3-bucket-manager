package safetext

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// r is the rune as a string; e is the escape Clean shows for it. Runes are
// given by number so this file holds no invisible characters.
func r(n rune) string { return string(n) }
func e(n rune) string { return fmt.Sprintf("%cu%04x", '\\', n) }

const bs = `\`

func TestCleanEscapesControlAndBidiRunes(t *testing.T) {
	cases := [][2]string{
		{"evil.sh\rnotes.txt", "evil.sh" + bs + "rnotes.txt"},
		{"a\nb", "a" + bs + "nb"},
		{"a\tb", "a" + bs + "tb"},
		{"x\x1b]0;PWNED\x07\x1b[2Jy", "x" + bs + "x1b]0;PWNED" + bs + "x07" + bs + "x1b[2Jy"},
		{"del\x7f", "del" + bs + "x7f"},
		{"nul\x00", "nul" + bs + "x00"},
		{"csi" + r(0x9b) + "2J", "csi" + e(0x9b) + "2J"},
		{"c1" + r(0x85), "c1" + e(0x85)},
		{"txt." + r(0x202e) + "exe", "txt." + e(0x202e) + "exe"},
		{"bad\xffutf8", "bad" + r(utf8.RuneError) + "utf8"},
		{"cut\xe2\x80", "cut" + r(utf8.RuneError) + r(utf8.RuneError)},
	}
	for _, n := range []rune{0x202a, 0x202b, 0x202c, 0x202d, 0x2066, 0x2067, 0x2068, 0x2069, 0x200e, 0x200f, 0x061c, 0xfeff, 0x2028, 0x2029} {
		cases = append(cases, [2]string{"a" + r(n) + "b", "a" + e(n) + "b"})
	}
	for _, c := range cases {
		if got := Clean(c[0]); got != c[1] {
			t.Errorf("Clean(%q) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestCleanLeavesNormalTextUntouched(t *testing.T) {
	for _, s := range []string{"", "plain.txt", "résumé.pdf", "資料/報告.xlsx", "emoji 🎉" + r(0x1f469) + r(0x200d) + r(0x1f4bb) + ".png", "back\\slash", "日本語 テキスト"} {
		if got := Clean(s); got != s {
			t.Errorf("Clean(%q) = %q, want unchanged", s, got)
		}
	}
}

func TestCleanOutputHasNoDangerousRunes(t *testing.T) {
	var all strings.Builder
	for n := rune(0); n < 0x3000; n++ {
		all.WriteRune(n)
	}
	all.WriteString("\xff\xfe" + r(0xfeff))
	out := Clean(all.String())
	if !utf8.ValidString(out) {
		t.Fatal("output is not valid UTF-8")
	}
	for _, n := range out {
		if Unsafe(n) {
			t.Fatalf("output contains %U", n)
		}
	}
}

func TestCleanDoesNotAllocateForCleanText(t *testing.T) {
	for _, s := range []string{"reports/2026/quarterly-summary-final.csv", "資料/報告.xlsx"} {
		if n := testing.AllocsPerRun(100, func() { _ = Clean(s) }); n != 0 {
			t.Fatalf("Clean(%q) allocated %v times", s, n)
		}
	}
}

func TestTerminalKeepsLayoutAndColourOnly(t *testing.T) {
	in := "\x1b[1;38;5;12mtitle\x1b[0m\nrow \x1b]52;c;ZXZpbA==\x07 \x1b[2J\rx" + r(0x9b) + r(0x202e)
	want := "\x1b[1;38;5;12mtitle\x1b[0m\nrow " + bs + "x1b]52;c;ZXZpbA==" + bs + "x07 " + bs + "x1b[2J" + bs + "rx" + e(0x9b) + e(0x202e)
	if got := Terminal(in); got != want {
		t.Fatalf("Terminal() = %q\nwant %q", got, want)
	}
	plain := "╭─┤ Files ├─╮\n│ ok │\x1b[0m"
	if Terminal(plain) != plain {
		t.Fatal("Terminal changed a clean frame")
	}
}

func BenchmarkCleanRow(b *testing.B) {
	s := "reports/2026/資料/quarterly-summary-final.csv"
	for i := 0; i < b.N; i++ {
		_ = Clean(s)
	}
}
