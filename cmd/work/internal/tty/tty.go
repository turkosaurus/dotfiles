package tty

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
)

// Escape returns s with every rune UnsafeRune reports, and every
// invalid UTF-8 byte, written as a visible \x{..} or \u{....} sequence,
// so text from GitHub or a plan cannot drive the terminal.
func Escape(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		switch {
		case r == utf8.RuneError && size == 1:
			fmt.Fprintf(&b, "\\x{%02x}", s[0])
		case UnsafeRune(r) && r < 0x100:
			fmt.Fprintf(&b, "\\x{%02x}", r)
		case UnsafeRune(r):
			fmt.Fprintf(&b, "\\u{%04x}", r)
		default:
			b.WriteString(s[:size])
		}
		s = s[size:]
	}
	return b.String()
}

// ErrNoTerminal reports that a prompt or editor needed a terminal on
// stdin and had none.
var ErrNoTerminal = errors.New("no terminal")

// Stdin reports whether stdin is a terminal. A character
// device check is not enough: /dev/null is one too.
func Stdin() bool { return term.IsTerminal(int(os.Stdin.Fd())) }

// UnsafeRune reports a rune that could make what a terminal shows differ
// from the text: anything but newline, tab, and printable runes, plus
// printable runes that draw nothing (variation selectors, fillers, and
// other default-ignorable or blank-looking letters).
func UnsafeRune(r rune) bool {
	if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
		return true
	}
	switch r {
	case '\u034f', '\u2800', '\u3164':
		return true
	}
	return unicode.Is(unicode.Variation_Selector, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r)
}
