package pluginkit

import (
	"fmt"
	"strings"
	"unicode"
)

// ShowHidden writes each character of s that nobody can see as its code point:
// "<U+202E>". Text can hold instructions only a model would read, in characters
// a person's screen shows nothing of, and code can be made to look like other
// code by turning part of it around; written out, either is plain to both. What
// the diff rendering, PRMetadata.Context and an Agent's tools give a model has
// been through it.
func ShowHidden(s string) string {
	if strings.IndexFunc(s, hidden) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if hidden(r) {
			fmt.Fprintf(&b, "<U+%04X>", r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// hidden reports whether r shows as nothing: a format character (direction
// marks and overrides, zero-width spaces and joiners, tags), a supplementary
// variation selector or a control character.
func hidden(r rune) bool {
	return unicode.Is(unicode.Cf, r) || (r >= 0xE0100 && r <= 0xE01EF) ||
		(unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t')
}
