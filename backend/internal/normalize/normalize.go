// Package normalize builds the search and sort keys shared by the scanner and the API.
// Both sides must use the same functions, otherwise LIKE queries stop matching.
package normalize

import (
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

var special = strings.NewReplacer(
	"ß", "ss", "æ", "ae", "Æ", "ae", "ø", "o", "Ø", "o", "œ", "oe", "Œ", "oe",
	"ł", "l", "Ł", "l", "đ", "d", "Đ", "d", "þ", "th", "Þ", "th",
)

// Fold lowercases s, strips diacritics, turns underscores into spaces and collapses whitespace.
func Fold(s string) string {
	s = special.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	space := true // suppresses leading and repeated spaces
	for _, r := range norm.NFD.String(s) {
		switch {
		case unicode.Is(unicode.Mn, r):
			continue
		case r == '_' || unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		space = false
	}
	return strings.TrimRight(b.String(), " ")
}

// Natural returns a key that sorts "track 2" before "track 10" under byte (COLLATE "C") comparison.
func Natural(s string) string {
	return padDigits(Fold(s))
}

func padDigits(f string) string {
	var b strings.Builder
	b.Grow(len(f) + 16)
	for i := 0; i < len(f); {
		if f[i] < '0' || f[i] > '9' {
			b.WriteByte(f[i])
			i++
			continue
		}
		j := i
		for j < len(f) && f[j] >= '0' && f[j] <= '9' {
			j++
		}
		d := strings.TrimLeft(f[i:j], "0")
		if len(d) < 10 {
			b.WriteString(strings.Repeat("0", 10-len(d)))
		}
		b.WriteString(d)
		i = j
	}
	return b.String()
}

// SortName is Natural without a leading article ("The Prodigy" sorts under P).
func SortName(s string, articles []string) string {
	f := Fold(s)
	for _, a := range articles {
		if p := a + " "; strings.HasPrefix(f, p) && len(f) > len(p) {
			f = f[len(p):]
			break
		}
	}
	return padDigits(f)
}

// Tokens splits a search query into folded words.
func Tokens(q string) []string {
	return strings.Fields(Fold(q))
}

var labelSuffix = regexp.MustCompile(`(records|recordings|recording|record|recs|rec|music|label|labels|ltd|limited|gmbh|inc|llc|productions|entertainment|group|international)$`)

// SameKey is the dedup key for labels and artists:
// no leading "The", no Records/Music/... suffix, letters and digits only.
// "Ninja_Tune", "Ninja Tune Records" and "ninja tune" give the same key.
func SameKey(s string) string {
	f := strings.TrimPrefix(Fold(s), "the ")
	var b strings.Builder
	for _, r := range f {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	k := b.String()
	for i := 0; i < 3; i++ {
		k2 := labelSuffix.ReplaceAllString(k, "")
		if k2 == k || k2 == "" {
			break
		}
		k = k2
	}
	if k == "" {
		k = f
	}
	return k
}

// EscapeLike escapes the LIKE wildcards in s.
func EscapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
