package tty

import (
	"strings"
	"unicode/utf8"
)

// clean keeps what a report may put on the console's screen: text, newlines,
// tabs and colour. Every other escape sequence and control character is
// dropped, so a journal entry or an error message carrying one cannot move the
// cursor, clear the screen or retitle the terminal.
func clean(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == 0x1b:
			i += escapeLen(s[i:], &b)
			continue
		case c == '\n' || c == '\t':
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
		case c >= utf8.RuneSelf:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 && c <= 0x9f {
				// The raw eight-bit spelling of a C1 control, which a
				// terminal accepting eight-bit controls reads as one.
				r = rune(c)
			}
			if r >= 0x80 && r <= 0x9f {
				// A C1 control: the eight-bit spelling of ESC and a
				// letter, so CSI and the string introducers carry a
				// sequence that is dropped with them.
				i += size + c1Len(s[i+size:], r)
				continue
			}
			if r == utf8.RuneError && size == 1 {
				// Any other byte that is not UTF-8 is shown as what it is.
				b.WriteRune(utf8.RuneError)
			} else {
				b.WriteString(s[i : i+size])
			}
			i += size
			continue
		default:
			b.WriteByte(c)
		}
		i++
	}
	return b.String()
}

// c1Len is the length of what follows the C1 control r: a CSI's parameters and
// final byte, or a control string up to its terminator.
func c1Len(s string, r rune) int {
	switch r {
	case 0x9b:
		for j := 0; j < len(s); j++ {
			switch {
			case s[j] >= 0x40 && s[j] <= 0x7e:
				return j + 1
			case s[j] < 0x20 || s[j] == 0x7f:
				// Cut short by a control, which is cleaned on its own.
				return j
			}
		}
		return len(s)
	case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
		// Rune by rune, so a byte inside another character is never
		// read as the terminator.
		for j := 0; j < len(s); {
			r, size := utf8.DecodeRuneInString(s[j:])
			switch {
			case s[j] == 0x07:
				return j + 1
			case r == 0x9c, r == utf8.RuneError && size == 1 && s[j] == 0x9c:
				// ST, in UTF-8 or in its raw eight-bit spelling.
				return j + size
			case s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\':
				return j + 2
			}
			j += size
		}
		return len(s)
	}
	return 0
}

// escapeLen is the length of the escape sequence at the start of s, writing it
// to b only when it sets colour.
func escapeLen(s string, b *strings.Builder) int {
	if len(s) < 2 {
		return len(s)
	}
	switch s[1] {
	case '[':
		for j := 2; j < len(s); j++ {
			switch c := s[j]; {
			case c >= 0x40 && c <= 0x7e:
				if c == 'm' && strings.Trim(s[2:j], "0123456789;:") == "" {
					b.WriteString(s[:j+1])
				}
				return j + 1
			case c < 0x20 || c > 0x7e:
				// A control inside a sequence, which a terminal acts on
				// where it stands: what came before is dropped, and the
				// control is cleaned as the byte it is.
				return j
			}
		}
		return len(s)
	case ']', 'P', '_', '^', 'X':
		for j := 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
		return len(s)
	}
	return 2
}
