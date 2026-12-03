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

// extendedPictographic is Extended_Pictographic from Unicode 18.0
// emoji-data.txt. The Go standard library has no table for it.
var extendedPictographic = &unicode.RangeTable{
	R16: []unicode.Range16{
		{Lo: 0x00a9, Hi: 0x00a9, Stride: 1},
		{Lo: 0x00ae, Hi: 0x00ae, Stride: 1},
		{Lo: 0x203c, Hi: 0x203c, Stride: 1},
		{Lo: 0x2049, Hi: 0x2049, Stride: 1},
		{Lo: 0x2122, Hi: 0x2122, Stride: 1},
		{Lo: 0x2139, Hi: 0x2139, Stride: 1},
		{Lo: 0x2194, Hi: 0x2199, Stride: 1},
		{Lo: 0x21a9, Hi: 0x21aa, Stride: 1},
		{Lo: 0x231a, Hi: 0x231b, Stride: 1},
		{Lo: 0x2328, Hi: 0x2328, Stride: 1},
		{Lo: 0x23cf, Hi: 0x23cf, Stride: 1},
		{Lo: 0x23e9, Hi: 0x23f3, Stride: 1},
		{Lo: 0x23f8, Hi: 0x23fa, Stride: 1},
		{Lo: 0x24c2, Hi: 0x24c2, Stride: 1},
		{Lo: 0x25aa, Hi: 0x25ab, Stride: 1},
		{Lo: 0x25b6, Hi: 0x25b6, Stride: 1},
		{Lo: 0x25c0, Hi: 0x25c0, Stride: 1},
		{Lo: 0x25fb, Hi: 0x25fe, Stride: 1},
		{Lo: 0x2600, Hi: 0x2604, Stride: 1},
		{Lo: 0x260e, Hi: 0x260e, Stride: 1},
		{Lo: 0x2611, Hi: 0x2611, Stride: 1},
		{Lo: 0x2614, Hi: 0x2615, Stride: 1},
		{Lo: 0x2618, Hi: 0x2618, Stride: 1},
		{Lo: 0x261d, Hi: 0x261d, Stride: 1},
		{Lo: 0x2620, Hi: 0x2620, Stride: 1},
		{Lo: 0x2622, Hi: 0x2623, Stride: 1},
		{Lo: 0x2626, Hi: 0x2626, Stride: 1},
		{Lo: 0x262a, Hi: 0x262a, Stride: 1},
		{Lo: 0x262e, Hi: 0x262f, Stride: 1},
		{Lo: 0x2638, Hi: 0x263a, Stride: 1},
		{Lo: 0x2640, Hi: 0x2640, Stride: 1},
		{Lo: 0x2642, Hi: 0x2642, Stride: 1},
		{Lo: 0x2648, Hi: 0x2653, Stride: 1},
		{Lo: 0x265f, Hi: 0x2660, Stride: 1},
		{Lo: 0x2663, Hi: 0x2663, Stride: 1},
		{Lo: 0x2665, Hi: 0x2666, Stride: 1},
		{Lo: 0x2668, Hi: 0x2668, Stride: 1},
		{Lo: 0x267b, Hi: 0x267b, Stride: 1},
		{Lo: 0x267e, Hi: 0x267f, Stride: 1},
		{Lo: 0x2692, Hi: 0x2697, Stride: 1},
		{Lo: 0x2699, Hi: 0x2699, Stride: 1},
		{Lo: 0x269b, Hi: 0x269c, Stride: 1},
		{Lo: 0x26a0, Hi: 0x26a1, Stride: 1},
		{Lo: 0x26a7, Hi: 0x26a7, Stride: 1},
		{Lo: 0x26aa, Hi: 0x26ab, Stride: 1},
		{Lo: 0x26b0, Hi: 0x26b1, Stride: 1},
		{Lo: 0x26bd, Hi: 0x26be, Stride: 1},
		{Lo: 0x26c4, Hi: 0x26c5, Stride: 1},
		{Lo: 0x26c8, Hi: 0x26c8, Stride: 1},
		{Lo: 0x26ce, Hi: 0x26cf, Stride: 1},
		{Lo: 0x26d1, Hi: 0x26d1, Stride: 1},
		{Lo: 0x26d3, Hi: 0x26d4, Stride: 1},
		{Lo: 0x26e9, Hi: 0x26ea, Stride: 1},
		{Lo: 0x26f0, Hi: 0x26f5, Stride: 1},
		{Lo: 0x26f7, Hi: 0x26fa, Stride: 1},
		{Lo: 0x26fd, Hi: 0x26fd, Stride: 1},
		{Lo: 0x2702, Hi: 0x2702, Stride: 1},
		{Lo: 0x2705, Hi: 0x2705, Stride: 1},
		{Lo: 0x2708, Hi: 0x270d, Stride: 1},
		{Lo: 0x270f, Hi: 0x270f, Stride: 1},
		{Lo: 0x2712, Hi: 0x2712, Stride: 1},
		{Lo: 0x2714, Hi: 0x2714, Stride: 1},
		{Lo: 0x2716, Hi: 0x2716, Stride: 1},
		{Lo: 0x271d, Hi: 0x271d, Stride: 1},
		{Lo: 0x2721, Hi: 0x2721, Stride: 1},
		{Lo: 0x2728, Hi: 0x2728, Stride: 1},
		{Lo: 0x2733, Hi: 0x2734, Stride: 1},
		{Lo: 0x2744, Hi: 0x2744, Stride: 1},
		{Lo: 0x2747, Hi: 0x2747, Stride: 1},
		{Lo: 0x274c, Hi: 0x274c, Stride: 1},
		{Lo: 0x274e, Hi: 0x274e, Stride: 1},
		{Lo: 0x2753, Hi: 0x2755, Stride: 1},
		{Lo: 0x2757, Hi: 0x2757, Stride: 1},
		{Lo: 0x2763, Hi: 0x2764, Stride: 1},
		{Lo: 0x2795, Hi: 0x2797, Stride: 1},
		{Lo: 0x27a1, Hi: 0x27a1, Stride: 1},
		{Lo: 0x27b0, Hi: 0x27b0, Stride: 1},
		{Lo: 0x27bf, Hi: 0x27bf, Stride: 1},
		{Lo: 0x2934, Hi: 0x2935, Stride: 1},
		{Lo: 0x2b05, Hi: 0x2b07, Stride: 1},
		{Lo: 0x2b1b, Hi: 0x2b1c, Stride: 1},
		{Lo: 0x2b50, Hi: 0x2b50, Stride: 1},
		{Lo: 0x2b55, Hi: 0x2b55, Stride: 1},
		{Lo: 0x3030, Hi: 0x3030, Stride: 1},
		{Lo: 0x303d, Hi: 0x303d, Stride: 1},
		{Lo: 0x3297, Hi: 0x3297, Stride: 1},
		{Lo: 0x3299, Hi: 0x3299, Stride: 1},
	},
	R32: []unicode.Range32{
		{Lo: 0x1f004, Hi: 0x1f004, Stride: 1},
		{Lo: 0x1f02c, Hi: 0x1f02f, Stride: 1},
		{Lo: 0x1f094, Hi: 0x1f09f, Stride: 1},
		{Lo: 0x1f0af, Hi: 0x1f0b0, Stride: 1},
		{Lo: 0x1f0c0, Hi: 0x1f0c0, Stride: 1},
		{Lo: 0x1f0cf, Hi: 0x1f0d0, Stride: 1},
		{Lo: 0x1f0f6, Hi: 0x1f0ff, Stride: 1},
		{Lo: 0x1f170, Hi: 0x1f171, Stride: 1},
		{Lo: 0x1f17e, Hi: 0x1f17f, Stride: 1},
		{Lo: 0x1f18e, Hi: 0x1f18e, Stride: 1},
		{Lo: 0x1f191, Hi: 0x1f19a, Stride: 1},
		{Lo: 0x1f1af, Hi: 0x1f1e5, Stride: 1},
		{Lo: 0x1f201, Hi: 0x1f20f, Stride: 1},
		{Lo: 0x1f21a, Hi: 0x1f21a, Stride: 1},
		{Lo: 0x1f22f, Hi: 0x1f22f, Stride: 1},
		{Lo: 0x1f232, Hi: 0x1f23a, Stride: 1},
		{Lo: 0x1f23c, Hi: 0x1f23f, Stride: 1},
		{Lo: 0x1f249, Hi: 0x1f25f, Stride: 1},
		{Lo: 0x1f266, Hi: 0x1f321, Stride: 1},
		{Lo: 0x1f324, Hi: 0x1f393, Stride: 1},
		{Lo: 0x1f396, Hi: 0x1f397, Stride: 1},
		{Lo: 0x1f399, Hi: 0x1f39b, Stride: 1},
		{Lo: 0x1f39e, Hi: 0x1f3f0, Stride: 1},
		{Lo: 0x1f3f3, Hi: 0x1f3f5, Stride: 1},
		{Lo: 0x1f3f7, Hi: 0x1f3fa, Stride: 1},
		{Lo: 0x1f400, Hi: 0x1f4fd, Stride: 1},
		{Lo: 0x1f4ff, Hi: 0x1f53d, Stride: 1},
		{Lo: 0x1f549, Hi: 0x1f54e, Stride: 1},
		{Lo: 0x1f550, Hi: 0x1f567, Stride: 1},
		{Lo: 0x1f56f, Hi: 0x1f570, Stride: 1},
		{Lo: 0x1f573, Hi: 0x1f57a, Stride: 1},
		{Lo: 0x1f587, Hi: 0x1f587, Stride: 1},
		{Lo: 0x1f58a, Hi: 0x1f58d, Stride: 1},
		{Lo: 0x1f590, Hi: 0x1f590, Stride: 1},
		{Lo: 0x1f595, Hi: 0x1f596, Stride: 1},
		{Lo: 0x1f5a4, Hi: 0x1f5a5, Stride: 1},
		{Lo: 0x1f5a8, Hi: 0x1f5a8, Stride: 1},
		{Lo: 0x1f5b1, Hi: 0x1f5b2, Stride: 1},
		{Lo: 0x1f5bc, Hi: 0x1f5bc, Stride: 1},
		{Lo: 0x1f5c2, Hi: 0x1f5c4, Stride: 1},
		{Lo: 0x1f5d1, Hi: 0x1f5d3, Stride: 1},
		{Lo: 0x1f5dc, Hi: 0x1f5de, Stride: 1},
		{Lo: 0x1f5e1, Hi: 0x1f5e1, Stride: 1},
		{Lo: 0x1f5e3, Hi: 0x1f5e3, Stride: 1},
		{Lo: 0x1f5e8, Hi: 0x1f5e8, Stride: 1},
		{Lo: 0x1f5ef, Hi: 0x1f5ef, Stride: 1},
		{Lo: 0x1f5f3, Hi: 0x1f5f3, Stride: 1},
		{Lo: 0x1f5fa, Hi: 0x1f64f, Stride: 1},
		{Lo: 0x1f680, Hi: 0x1f6c5, Stride: 1},
		{Lo: 0x1f6cb, Hi: 0x1f6d2, Stride: 1},
		{Lo: 0x1f6d5, Hi: 0x1f6e5, Stride: 1},
		{Lo: 0x1f6e9, Hi: 0x1f6e9, Stride: 1},
		{Lo: 0x1f6eb, Hi: 0x1f6f0, Stride: 1},
		{Lo: 0x1f6f3, Hi: 0x1f6ff, Stride: 1},
		{Lo: 0x1f7dc, Hi: 0x1f7f0, Stride: 1},
		{Lo: 0x1f80c, Hi: 0x1f80f, Stride: 1},
		{Lo: 0x1f848, Hi: 0x1f84f, Stride: 1},
		{Lo: 0x1f85a, Hi: 0x1f85f, Stride: 1},
		{Lo: 0x1f888, Hi: 0x1f88f, Stride: 1},
		{Lo: 0x1f8ae, Hi: 0x1f8af, Stride: 1},
		{Lo: 0x1f8bc, Hi: 0x1f8bf, Stride: 1},
		{Lo: 0x1f8c2, Hi: 0x1f8cf, Stride: 1},
		{Lo: 0x1f8d9, Hi: 0x1f8ff, Stride: 1},
		{Lo: 0x1f90c, Hi: 0x1f93a, Stride: 1},
		{Lo: 0x1f93c, Hi: 0x1f945, Stride: 1},
		{Lo: 0x1f947, Hi: 0x1f9ff, Stride: 1},
		{Lo: 0x1fa58, Hi: 0x1fa5f, Stride: 1},
		{Lo: 0x1fa6e, Hi: 0x1faff, Stride: 1},
		{Lo: 0x1fc00, Hi: 0x1fffd, Stride: 1},
	},
}

// isEmoji reports whether r is Extended_Pictographic: a rune that a
// variation selector or ZWJ can follow in an emoji sequence.
func isEmoji(r rune) bool { return unicode.Is(extendedPictographic, r) }

// isZWJEmoji reports whether r can stand next to a ZWJ in an emoji ZWJ
// sequence. That is Extended_Pictographic from U+2194 up: every rune
// below U+1F000 in Unicode 18.0's emoji-zwj-sequences.txt is at or above
// U+2194, so the text-like symbols below it (copyright, registered,
// trade mark, information, double exclamation) never take a ZWJ.
func isZWJEmoji(r rune) bool { return r >= 0x2194 && isEmoji(r) }

// isEmojiModifier reports whether r is a skin-tone modifier, which comes
// between an emoji and a following ZWJ.
func isEmojiModifier(r rune) bool { return r >= 0x1f3fb && r <= 0x1f3ff }

// unsafeAt reports whether r, which starts at byte i of s, must be
// escaped there. It is Unsafe(r) with exceptions that depend on the
// neighbours:
//   - a variation selector U+FE0E/U+FE0F straight after an
//     Extended_Pictographic rune, and VS16 in a keycap (# * or a digit,
//     VS16, U+20E3);
//   - tag characters in an RGI subdivision flag (inSubdivisionFlag);
//   - ZWNJ or ZWJ between two letters or marks of the same script, when
//     that script's spelling uses joiners (joiningScripts), as Persian
//     and Indic names do;
//   - ZWJ between two emoji that can form ZWJ sequences (isZWJEmoji; an
//     emoji's own variation selector or skin-tone modifier may come
//     between it and the ZWJ).
//
// Anywhere else, for example between Latin, Cyrillic, Greek or Han
// letters, a joiner changes nothing visible, so it is escaped there.
func unsafeAt(s string, i int, r rune) bool {
	if !Unsafe(r) {
		return false
	}
	if isTagSpec(r) {
		return !inSubdivisionFlag(s, i)
	}
	prev, _ := utf8.DecodeLastRuneInString(s[:i])
	switch r {
	case 0xfe0e, 0xfe0f:
		if r == 0xfe0f && strings.ContainsRune("#*0123456789", prev) {
			// A keycap: # * or a digit, VS16, U+20E3.
			next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
			return next != 0x20e3
		}
		return !isEmoji(prev)
	case 0xe007f:
		return !inSubdivisionFlag(s, i)
	case 0x200c, 0x200d:
		next, _ := utf8.DecodeRuneInString(s[i+utf8.RuneLen(r):])
		if sc := joiningScript(prev); sc != nil && sc == joiningScript(next) {
			return false
		}
		if r == 0x200d {
			// Step back over the emoji's own variation selector or
			// skin-tone modifier.
			if j := i - utf8.RuneLen(prev); prev == 0xfe0e || prev == 0xfe0f || isEmojiModifier(prev) {
				prev, _ = utf8.DecodeLastRuneInString(s[:j])
			}
			return !isZWJEmoji(prev) || !isZWJEmoji(next)
		}
	}
	return true
}

// isTagSpec reports whether r is a tag character that can spell a
// subdivision code: U+E0020-U+E007E. U+E007F CANCEL TAG ends the code.
func isTagSpec(r rune) bool { return r >= 0xe0020 && r <= 0xe007e }

// subdivisionFlags are the RGI subdivision flags, the only tag sequences
// kept: U+1F3F4 WAVING BLACK FLAG, the code in tag characters, and U+E007F
// CANCEL TAG. Any other tag text would show as a plain black flag, so two
// names could look the same.
var subdivisionFlags = []string{
	subdivisionFlag("gbeng"), // England
	subdivisionFlag("gbsct"), // Scotland
	subdivisionFlag("gbwls"), // Wales
}

func subdivisionFlag(code string) string {
	var b strings.Builder
	b.WriteRune(0x1f3f4)
	for _, c := range code {
		b.WriteRune(0xe0000 + c)
	}
	b.WriteRune(0xe007f)
	return b.String()
}

// inSubdivisionFlag reports whether the tag character at byte i of s is
// part of one of subdivisionFlags. Every rune of those sequences is four
// bytes long, so each candidate start is a fixed offset before i, and the
// check costs the same however long a run of tags is.
func inSubdivisionFlag(s string, i int) bool {
	for _, f := range subdivisionFlags {
		for off := 4; off < len(f); off += 4 {
			if start := i - off; start >= 0 && strings.HasPrefix(s[start:], f) {
				return true
			}
		}
	}
	return false
}

// joiningScripts are the scripts whose ordinary spelling uses ZWNJ or ZWJ
// between letters: the cursive joining scripts (Arabic, Syriac, N'Ko,
// Mongolian, Phags-pa) and the Brahmic scripts whose conjuncts, half forms
// and vowel forms they control (Devanagari, Bengali, Gurmukhi, Gujarati,
// Oriya, Tamil, Telugu, Kannada, Malayalam, Sinhala, Khmer, Myanmar).
// Tibetan and Thai are left out: their spelling does not use joiners, and
// in any other script a joiner only makes two names look the same.
//
// Residual risk, accepted to keep ordinary Persian and Indic names
// working: inside these scripts a joiner that changes nothing visible is
// still kept, for example ZWNJ after an Arabic letter that does not join
// to the left, or ZWJ in Devanagari with no virama before it. Two such
// names can look the same. Telling those cases apart needs Unicode's
// joining-type and Indic syllabic data, which Go does not ship.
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
// backslash becomes \\, so the text itself cannot fake an escape. Each
// byte of invalid UTF-8 becomes \xHH, so it is not confused with a
// literal U+FFFD, and the output always decodes unambiguously. Other
// text, including accents, CJK, emoji sequences and joiners in Persian or
// Indic words, is unchanged. Clean does not allocate when s is already
// safe.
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
		fmt.Fprintf(b, `\x%02x`, s[i])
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
