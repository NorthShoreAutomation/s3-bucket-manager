package safetext

import (
	"fmt"
	"strings"
	"testing"
	"time"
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
		// Invalid UTF-8 is shown byte by byte, so it cannot be confused
		// with a literal U+FFFD, which is left alone.
		{"bad\xffutf8", "bad" + bs + "xffutf8"},
		{"cut\xe2\x80", "cut" + bs + "xe2" + bs + "x80"},
		{"lit" + r(utf8.RuneError) + "\xff", "lit" + r(utf8.RuneError) + bs + "xff"},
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

// Invisible format runes (Unicode category Cf) can hide inside a name so
// that "invoice<U+2063>.pdf" shows as "invoice.pdf". All of them are
// escaped, including ZWJ: an emoji ZWJ sequence then shows its parts and
// the joiner, which is the price of never showing a disguised name.
func TestCleanEscapesInvisibleFormatRunes(t *testing.T) {
	for _, n := range []rune{0x00ad, 0x180e, 0x200b, 0x200c, 0x200d, 0x2060, 0x2061, 0x2062, 0x2063, 0x2064,
		0x206a, 0x206b, 0x206c, 0x206d, 0x206e, 0x206f, 0xfff9, 0xfffa, 0xfffb, 0x110bd, 0xe0001, 0xe0020, 0xe0041, 0xe007f} {
		in := "invoice" + r(n) + ".pdf"
		if !Unsafe(n) {
			t.Errorf("Unsafe(%U) = false", n)
		}
		got := Clean(in)
		if got == in || strings.ContainsRune(got, n) {
			t.Errorf("Clean(%q) = %q, want %U escaped", in, got, n)
		}
	}
	// Runes past U+FFFF get an unambiguous eight-digit escape.
	if got, want := Clean("a"+r(0xe0041)+"1"), "a"+bs+"U000e00411"; got != want {
		t.Errorf("Clean = %q, want %q", got, want)
	}
}

// Default-ignorable code points render as nothing, so each one could hide
// inside a name: "invoice<U+034F>.pdf" shows as "invoice.pdf". Every
// range of Unicode's Default_Ignorable_Code_Point is escaped.
func TestCleanEscapesDefaultIgnorableRunes(t *testing.T) {
	for _, n := range []rune{0x034f, 0x115f, 0x1160, 0x17b4, 0x17b5, 0x180b, 0x180c, 0x180d, 0x180f, 0x2065, 0x3164,
		0xfe00, 0xfe0e, 0xfe0f, 0xffa0, 0xfff0, 0xfff8, 0x1bca0, 0x1d173, 0xe0000, 0xe0002, 0xe0080, 0xe0100, 0xe01ef, 0xe01f0, 0xe0fff} {
		in := "invoice" + r(n) + ".pdf"
		if !Unsafe(n) {
			t.Errorf("Unsafe(%U) = false", n)
		}
		if got := Clean(in); strings.ContainsRune(got, n) {
			t.Errorf("Clean(%q) = %q, want %U escaped", in, got, n)
		}
	}
	for _, n := range []rune{0x034e, 0x1161, 0x17b6, 0x3165, 0xfe10, 0xffa1, 0xe1000} {
		if Unsafe(n) {
			t.Errorf("Unsafe(%U) = true, want false", n)
		}
	}
}

// A text or emoji variation selector straight after an emoji is how
// ordinary emoji are written, so it is kept there and nowhere else.
func TestCleanKeepsVariationSelectorAfterEmoji(t *testing.T) {
	for _, s := range []string{
		r(0x2764) + r(0xfe0f) + " love.png", // red heart
		"sun " + r(0x2600) + r(0xfe0e),      // sun, text style
		r(0x203c) + r(0xfe0f) + ".txt",      // double exclamation (Extended_Pictographic, Po)
		r(0x1f3f3) + r(0xfe0f) + ".png",     // white flag
		"brand" + r(0x2122) + r(0xfe0f),     // trade mark, emoji style
	} {
		if got := Clean(s); got != s {
			t.Errorf("Clean(%q) = %q, want unchanged", s, got)
		}
	}
	for _, s := range []string{"a" + r(0xfe0f), r(0xfe0f) + "a", "1" + r(0xfe0f),
		"a" + r(0x2500) + r(0xfe0f) + ".pdf", r(0x2e80) + r(0xfe0f), // So, but not Extended_Pictographic
		r(0x2764) + r(0xfe0f) + r(0xfe0f), r(0x2764) + r(0xfe01)} {
		if got := Clean(s); !strings.Contains(got, bs+"u") {
			t.Errorf("Clean(%q) = %q, want the variation selector escaped", s, got)
		}
	}
}

// ZWNJ and ZWJ are part of ordinary Persian and Indic spelling and of
// emoji sequences, so they are kept between two letters or marks of the
// same script that uses joiners, and ZWJ between two emoji.
// Anywhere else they only hide something, and are escaped.
func TestCleanJoinersOnlyWhereTheyJoin(t *testing.T) {
	keep := []string{
		r(0x0645) + r(0x06cc) + r(0x200c) + r(0x062e) + ".pdf",                       // Persian "mi-kh", ZWNJ
		r(0x0915) + r(0x094d) + r(0x200d) + r(0x0937),                                // Devanagari half form, ZWJ after virama
		r(0x0d23) + r(0x0d4d) + r(0x200d) + r(0x0d1f),                                // Malayalam, ZWJ after virama
		r(0x0dbb) + r(0x0dca) + r(0x200d) + r(0x0dba),                                // Sinhala yansaya
		r(0x1780) + r(0x200c) + r(0x17cb),                                            // Khmer
		r(0x1f468) + r(0x200d) + r(0x1f469) + r(0x200d) + r(0x1f467) + ".jpg",        // family
		r(0x1f3f3) + r(0xfe0f) + r(0x200d) + r(0x1f308),                              // rainbow flag
		r(0x1f469) + r(0x1f3fd) + r(0x200d) + r(0x1f4bb),                             // technologist, skin tone
		r(0x1f469) + r(0x200d) + r(0x2764) + r(0xfe0f) + r(0x200d) + r(0x1f468) + "", // couple with heart
	}
	for _, s := range keep {
		if got := Clean(s); got != s {
			t.Errorf("Clean(%q) = %q, want unchanged", s, got)
		}
		if got := Terminal(s); got != s {
			t.Errorf("Terminal(%q) = %q, want unchanged", s, got)
		}
	}
	escape := []string{
		"in" + r(0x200b) + "voice", "in" + r(0x200d) + "voice", "in" + r(0x200c) + "voice",
		r(0x200d) + r(0x0645), r(0x0645) + r(0x200c), r(0x0645) + r(0x200c) + "a",
		r(0x0645) + r(0x200c) + r(0x0915),                    // two different scripts
		r(0x1f468) + r(0x200c) + r(0x1f469),                  // ZWNJ is not an emoji joiner
		r(0x1f468) + r(0x200d) + "a",                         // emoji then a letter
		"brand" + r(0x2122) + r(0x200d) + r(0x00ae) + ".pdf", // in no emoji ZWJ sequence
		r(0x2500) + r(0x200d) + r(0x2500),                    // So, not Extended_Pictographic
		r(0x2e80) + r(0x200d) + r(0x1f468),
		"1" + r(0x200d) + "2", "a" + r(0x0301) + r(0x200d) + "b", // Common, Inherited
		// Scripts that do not use joiners: the name looks the same without.
		r(0x043e) + r(0x0442) + r(0x200d) + r(0x0447) + r(0x0435) + r(0x0442) + ".pdf", // Cyrillic
		r(0x03b1) + r(0x200d) + r(0x03b2) + ".pdf",                                     // Greek
		r(0x5831) + r(0x200c) + r(0x544a) + ".xlsx",                                    // Han
		r(0x05e9) + r(0x200d) + r(0x05dc) + ".txt",                                     // Hebrew
		r(0xd55c) + r(0x200c) + r(0xae00) + ".txt",                                     // Hangul
		r(0x0e01) + r(0x200d) + r(0x0e02),                                              // Thai
		r(0x0f40) + r(0x200d) + r(0x0f41),                                              // Tibetan
	}
	for _, s := range escape {
		got := Clean(s)
		if !strings.Contains(got, e(0x200c)) && !strings.Contains(got, e(0x200d)) && !strings.Contains(got, e(0x200b)) {
			t.Errorf("Clean(%q) = %q, want the joiner escaped", s, got)
		}
		if Terminal(s) != got {
			t.Errorf("Terminal(%q) = %q, want %q", s, Terminal(s), got)
		}
	}
}

// A literal backslash is escaped too, so an escape in Clean's output can
// only have come from Clean: the text `a\u200bb` and "a<ZWSP>b" differ.
func TestCleanEscapesBackslash(t *testing.T) {
	if got, want := Clean(`back\slash`), `back\\slash`; got != want {
		t.Errorf("Clean = %q, want %q", got, want)
	}
	literal := "a" + bs + "u200bb"
	if Clean(literal) == Clean("a"+r(0x200b)+"b") {
		t.Errorf("Clean(%q) and Clean(a<ZWSP>b) look the same: %q", literal, Clean(literal))
	}
	// Terminal works on text that Clean already escaped; it leaves
	// backslashes alone.
	if got := Terminal(`a\\b`); got != `a\\b` {
		t.Errorf("Terminal = %q", got)
	}
}

// tags spells s in Unicode tag characters.
func tags(s string) string {
	var b strings.Builder
	for _, c := range s {
		b.WriteRune(0xe0000 + c)
	}
	return b.String()
}

// Keycaps and subdivision flags are RGI emoji built from runes that are
// escaped elsewhere: VS16 before U+20E3, and tag characters after U+1F3F4
// up to the cancel tag U+E007F.
func TestCleanKeepsKeycapsAndSubdivisionFlags(t *testing.T) {
	flag := func(code string) string { return r(0x1f3f4) + tags(code) + r(0xe007f) }
	keep := []string{
		"9" + r(0xfe0f) + r(0x20e3), "#" + r(0xfe0f) + r(0x20e3) + ".txt", "*" + r(0xfe0f) + r(0x20e3),
		flag("gbeng") + " england.png", flag("gbsct"), "wales " + flag("gbwls") + ".png",
	}
	for _, s := range keep {
		if got := Clean(s); got != s {
			t.Errorf("Clean(%q) = %q, want unchanged", s, got)
		}
		if got := Terminal(s); got != s {
			t.Errorf("Terminal(%q) = %q, want unchanged", s, got)
		}
	}
	escape := []string{
		"a" + r(0xfe0f) + r(0x20e3),         // not a keycap base
		"invoice" + tags("x") + ".pdf",      // stray tag
		r(0x1f3f4) + tags("gbeng") + ".png", // no cancel tag
		"a" + tags("gbeng") + r(0xe007f),    // no black flag
		r(0x1f3f4) + r(0xe007f),             // cancel tag alone
		"x" + r(0xe007f),                    // stray cancel tag
		// Well formed but not RGI: a black flag carrying any tag text
		// would make two names look the same.
		flag("usca"), flag("gbeng1"), flag("zz"), flag("hidden text"),
		"a" + flag("gbeng"[:4]) + ".png",
		r(0x1f3f4) + tags("xgbeng") + r(0xe007f),                 // RGI code inside a longer run
		r(0x1f3f4) + tags("gb") + "x" + tags("eng") + r(0xe007f), // broken run
	}
	for _, s := range escape {
		got := Clean(s)
		if !strings.Contains(got, bs+"u") && !strings.Contains(got, bs+"U") {
			t.Errorf("Clean(%q) = %q, want an escape", s, got)
		}
		if Terminal(s) != got {
			t.Errorf("Terminal(%q) = %q, want %q", s, Terminal(s), got)
		}
	}
}

// A long run of tag characters is checked in linear time: each tag looks
// at a bounded window, not the whole run.
func TestCleanLongTagRunIsLinear(t *testing.T) {
	long := r(0x1f3f4) + strings.Repeat(tags("g"), 200000) + r(0xe007f)
	start := time.Now()
	out := Clean(long)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("Clean of a %d-byte tag run took %v", len(long), d)
	}
	if strings.ContainsRune(out, 0xe0067) {
		t.Fatal("tag run not escaped")
	}
}

func TestCleanLeavesNormalTextUntouched(t *testing.T) {
	for _, s := range []string{"", "plain.txt", "résumé.pdf", "資料/報告.xlsx", "emoji 🎉" + r(0x1f469) + r(0x200d) + r(0x1f4bb) + ".png", "日本語 テキスト"} {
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
	for n := rune(0xe0000); n < 0xe1000; n++ {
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
	in := "\x1b[1;38;5;12mtitle\x1b[0m\nrow \x1b]52;c;ZXZpbA==\x07 \x1b[2J\rx" + r(0x9b) + r(0x202e) + "\xff"
	want := "\x1b[1;38;5;12mtitle\x1b[0m\nrow " + bs + "x1b]52;c;ZXZpbA==" + bs + "x07 " + bs + "x1b[2J" + bs + "rx" + e(0x9b) + e(0x202e) + bs + "xff"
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
