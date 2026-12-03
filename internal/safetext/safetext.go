// Package safetext makes text from outside s3m safe to print to a terminal.
//
// Object keys, bucket and user names, server file names, URLs and error
// messages can contain control characters, terminal escape sequences and
// Unicode direction overrides. Printed as-is they can move the cursor,
// retitle or clear the screen, write to the clipboard (OSC 52), or make
// "evil.sh\rnotes.txt" look like "notes.txt". Clean replaces each such
// rune with a visible escape so the text shows what it really contains.
package safetext

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Unsafe reports whether r is unsafe on its own, without looking at the
// text around it: C0 controls (tab and newline included), DEL, C1
// controls, the line and paragraph separators, every Unicode format rune
// (category Cf) and every default-ignorable code point.
//
// Cf holds the runes that reorder text (bidi embeddings, overrides and
// isolates, LRM/RLM/ALM) and invisible ones (zero width space, joiners,
// word joiner, invisible operators, soft hyphen, BOM, tag characters).
// Default_Ignorable_Code_Point adds runes that render as nothing although
// they are marks or letters: the combining grapheme joiner, variation
// selectors, Hangul fillers, Khmer inherent vowels and Mongolian free
// variation selectors. Any of them can hide inside a name.
//
// Clean and Terminal keep a few of these where the text around them shows
// they are doing their ordinary job: see unsafeAt.
func Unsafe(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x2028, r == 0x2029:
		return true
	case r < 0xa0:
		return false
	}
	return unicode.Is(unicode.Cf, r) || unicode.Is(defaultIgnorable, r)
}

// defaultIgnorable is Default_Ignorable_Code_Point from Unicode 18.0
// DerivedCoreProperties.txt. The Go standard library has no table for it.
var defaultIgnorable = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00ad, Hi: 0x00ad, Stride: 1},
		{Lo: 0x034f, Hi: 0x034f, Stride: 1},
		{Lo: 0x061c, Hi: 0x061c, Stride: 1},
		{Lo: 0x115f, Hi: 0x1160, Stride: 1},
		{Lo: 0x17b4, Hi: 0x17b5, Stride: 1},
		{Lo: 0x180b, Hi: 0x180f, Stride: 1},
		{Lo: 0x200b, Hi: 0x200f, Stride: 1},
		{Lo: 0x202a, Hi: 0x202e, Stride: 1},
		{Lo: 0x2060, Hi: 0x206f, Stride: 1},
		{Lo: 0x3164, Hi: 0x3164, Stride: 1},
		{Lo: 0xfe00, Hi: 0xfe0f, Stride: 1},
		{Lo: 0xfeff, Hi: 0xfeff, Stride: 1},
		{Lo: 0xffa0, Hi: 0xffa0, Stride: 1},
		{Lo: 0xfff0, Hi: 0xfff8, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1bca0, Hi: 0x1bca3, Stride: 1},
		{Lo: 0x1d173, Hi: 0x1d17a, Stride: 1},
		{Lo: 0xe0000, Hi: 0xe0fff, Stride: 1},
	},
}

// isEmoji approximates Extended_Pictographic, which Go has no table for:
// symbols (So, but not U+FFFD, which stands for invalid input), the few
// Extended_Pictographic runes outside So below U+1F000, and the whole
// U+1F000-U+1FFFD block, which also takes in the skin-tone modifiers.
func isEmoji(r rune) bool {
	switch {
	case r == utf8.RuneError:
		return false
	case r >= 0x1f000 && r <= 0x1fffd:
		return true
	case r == 0x203c, r == 0x2049, r == 0x2139, r == 0x2194, r >= 0x25fb && r <= 0x25fe,
		r == 0x2934, r == 0x2935, r == 0x3030, r == 0x303d:
		return true
	}
	return unicode.Is(unicode.So, r)
}

// unsafeAt reports whether r, which starts at byte i of s, must be
// escaped there. It is Unsafe(r) with exceptions that depend on the
// neighbours:
//   - a variation selector U+FE0E/U+FE0F straight after an emoji;
//   - ZWNJ or ZWJ between two letters or marks of the same script, when
//     that script's spelling uses joiners (joiningScripts), as Persian
//     and Indic names do;
//   - ZWJ between two emoji (an emoji's own variation selector may come
//     between it and the ZWJ), as in emoji ZWJ sequences.
//
// Anywhere else, for example between Latin, Cyrillic, Greek or Han
// letters, a joiner changes nothing visible, so it is escaped there.
func unsafeAt(s string, i int, r rune) bool {
	if !Unsafe(r) {
		return false
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:i])
	switch r {
	case 0xfe0e, 0xfe0f:
		return !isEmoji(prev)
	case 0x200c, 0x200d:
		next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
		if sc := joiningScript(prev); sc != nil && sc == joiningScript(next) {
			return false
		}
		if r == 0x200d {
			if prev == 0xfe0e || prev == 0xfe0f {
				prev, _ = utf8.DecodeLastRuneInString(s[:i-utf8.RuneLen(prev)])
			}
			return !isEmoji(prev) || !isEmoji(next)
		}
	}
	return true
}

// joiningScripts are the scripts whose ordinary spelling uses ZWNJ or ZWJ
// between letters: the cursive joining scripts (Arabic, Syriac, N'Ko,
// Mongolian, Phags-pa) and the Brahmic scripts whose conjuncts, half forms
// and vowel forms they control (Devanagari, Bengali, Gurmukhi, Gujarati,
// Oriya, Tamil, Telugu, Kannada, Malayalam, Sinhala, Khmer, Myanmar).
// Tibetan and Thai are left out: their spelling does not use joiners, and
// in any other script a joiner only makes two names look the same.
var joiningScripts = []*unicode.RangeTable{
	unicode.Arabic, unicode.Syriac, unicode.Nko, unicode.Mongolian, unicode.Phags_Pa,
	unicode.Devanagari, unicode.Bengali, unicode.Gurmukhi, unicode.Gujarati, unicode.Oriya,
	unicode.Tamil, unicode.Telugu, unicode.Kannada, unicode.Malayalam, unicode.Sinhala,
	unicode.Khmer, unicode.Myanmar,
}

// joiningScript is the script table of r when r is a letter or mark of one
// of joiningScripts, or nil.
func joiningScript(r rune) *unicode.RangeTable {
	if !unicode.IsLetter(r) && !unicode.IsMark(r) {
		return nil
	}
	for _, t := range joiningScripts {
		if unicode.Is(t, r) {
			return t
		}
	}
	return nil
}

// Clean returns s with every unsafe rune replaced by a visible escape:
// \t, \n, \r, \xHH for other C0 controls and DEL, \uHHHH for C1, format
// and default-ignorable runes, and \UHHHHHHHH for those past U+FFFF. A
// backslash becomes \\, so the text itself cannot fake an escape.
// Invalid UTF-8 becomes U+FFFD. Other text, including accents, CJK and
// emoji sequences, and joiners in Persian or Indic words, is unchanged.
// Clean does not allocate when s is already safe.
func Clean(s string) string {
	i := firstUnsafe(s)
	if i < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:i])
	writeClean(&b, s, i)
	return b.String()
}

// firstUnsafe is the byte offset of the first unsafe rune or invalid
// UTF-8 byte in s, or -1.
func firstUnsafe(s string) int {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f || c == '\\' {
				return i
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || unsafeAt(s, i, r) {
			return i
		}
		i += size
	}
	return -1
}

// writeClean writes s[from:] to b, escaped. Neighbours are read from all
// of s.
func writeClean(b *strings.Builder, s string, from int) {
	for i := from; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == '\\' {
			b.WriteString(`\\`)
			i++
			continue
		}
		writeRune(b, s, i, r, size)
		i += size
	}
}

func writeRune(b *strings.Builder, s string, i int, r rune, size int) {
	switch {
	case r == utf8.RuneError && size == 1:
		b.WriteRune(utf8.RuneError)
	case !unsafeAt(s, i, r):
		b.WriteRune(r)
	default:
		writeEscape(b, r)
	}
}

func writeEscape(b *strings.Builder, r rune) {
	switch {
	case r == '\t':
		b.WriteString(`\t`)
	case r == '\n':
		b.WriteString(`\n`)
	case r == '\r':
		b.WriteString(`\r`)
	case r < 0x80:
		fmt.Fprintf(b, `\x%02x`, r)
	case r > 0xffff:
		fmt.Fprintf(b, `\U%08x`, r)
	default:
		fmt.Fprintf(b, `\u%04x`, r)
	}
}

// Terminal is a last line of defence for a fully rendered screen. It keeps
// newlines and SGR colour sequences (ESC [ digits ; : m), which s3m's own
// styling produces, and escapes every other unsafe rune as Clean does. It
// leaves backslashes alone: the screen holds text Clean already escaped.
// External text must still be passed through Clean before it is styled:
// Terminal cannot tell an injected colour sequence or newline from s3m's.
func Terminal(s string) string {
	if !needsTerminalClean(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for i := 0; i < len(s); {
		if n := sgrLen(s[i:]); n > 0 {
			b.WriteString(s[i : i+n])
			i += n
			continue
		}
		if s[i] == '\n' {
			b.WriteByte('\n')
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		writeRune(&b, s, i, r, size)
		i += size
	}
	return b.String()
}

func needsTerminalClean(s string) bool {
	for i := 0; i < len(s); {
		if n := sgrLen(s[i:]); n > 0 {
			i += n
			continue
		}
		if s[i] == '\n' {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || unsafeAt(s, i, r) {
			return true
		}
		i += size
	}
	return false
}

// sgrLen is the length of the SGR sequence at the start of s, or 0.
func sgrLen(s string) int {
	if len(s) < 3 || s[0] != 0x1b || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9', c == ';', c == ':':
		case c == 'm':
			return i + 1
		default:
			return 0
		}
	}
	return 0
}
