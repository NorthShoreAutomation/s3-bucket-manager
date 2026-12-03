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

// Unsafe reports whether r must not reach a terminal as-is: C0 controls
// (tab and newline included), DEL, C1 controls, the line and paragraph
// separators, and every Unicode format rune (category Cf). Cf holds the
// runes that reorder text (bidi embeddings, overrides and isolates,
// LRM/RLM/ALM) and the invisible ones that can hide inside a name (zero
// width space, joiners, word joiner, invisible operators, soft hyphen,
// BOM, interlinear annotation marks, tag characters).
//
// ZWJ (U+200D) is included on purpose: it is what joins emoji sequences,
// but it is equally invisible between letters, and s3m shows names so the
// user can tell them apart. An emoji ZWJ sequence is shown with its joiner
// escaped.
func Unsafe(r rune) bool {
	switch {
	case r < 0x20, r == 0x7f, r >= 0x80 && r <= 0x9f:
		return true
	case r == 0x2028, r == 0x2029:
		return true
	case r < 0xa0:
		return false
	}
	return unicode.Is(unicode.Cf, r)
}

// Clean returns s with every Unsafe rune replaced by a visible escape:
// \t, \n, \r, \xHH for other C0 controls and DEL, \uHHHH for C1 and
// format runes, and \UHHHHHHHH for format runes past U+FFFF. Invalid
// UTF-8 becomes U+FFFD. Other text, including accents, CJK and emoji, is
// unchanged (an emoji ZWJ sequence shows its joiner escaped). Clean does
// not allocate when s is already safe.
func Clean(s string) string {
	i := firstUnsafe(s)
	if i < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:i])
	writeClean(&b, s[i:])
	return b.String()
}

// firstUnsafe is the byte offset of the first unsafe rune or invalid
// UTF-8 byte in s, or -1.
func firstUnsafe(s string) int {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f {
				return i
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size == 1) || Unsafe(r) {
			return i
		}
		i += size
	}
	return -1
}

func writeClean(b *strings.Builder, s string) {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case !Unsafe(r):
			b.WriteRune(r)
		default:
			writeEscape(b, r)
		}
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
// styling produces, and escapes every other unsafe rune as Clean does.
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
		i += size
		switch {
		case r == utf8.RuneError && size == 1:
			b.WriteRune(utf8.RuneError)
		case !Unsafe(r):
			b.WriteRune(r)
		default:
			writeEscape(&b, r)
		}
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
		j := firstUnsafe(s[i : i+min(len(s)-i, utf8.UTFMax)])
		if j == 0 {
			return true
		}
		_, size := utf8.DecodeRuneInString(s[i:])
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
