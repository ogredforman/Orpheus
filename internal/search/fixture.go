package search

import (
	"strings"
	"unicode"
)

// FixtureKey turns a query, an "artist title" pair, or a URL into a fixture file name stem:
// lowercase, with each run of non-letter/digit characters replaced by "-". It is deliberately
// independent of query normalization, so retuning normalization never renames fixtures.
func FixtureKey(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(s) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
		gap = false
	}
	return b.String()
}
