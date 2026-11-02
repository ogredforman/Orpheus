package search

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Query is a normalized search query (SPEC §7.1 step 2).
type Query struct {
	Raw      string
	Tokens   []string
	Variants []string // canonical variant words the query asks for, in variantWords order
}

// variantWords are the non-studio markers from SPEC §5 "Studio recording by default".
// Multi-word entries match as consecutive tokens. Add new variant words here only.
var variantWords = []string{
	"live", "remix", "cover", "acoustic", "karaoke", "sped up", "slowed", "nightcore", "instrumental",
	"demo", "unplugged",
}

// variantAliases map a variant word to the one it implies: an unplugged session is live.
var variantAliases = map[string]string{"unplugged": "live"}

// droppedGTail matches a g-dropped "-in'" word ending, so "believin'" reads as "believing".
var droppedGTail = regexp.MustCompile(`(\pL)in['’]($|[^\pL\pN])`)

// Normalize lowercases and Unicode-folds s, strips apostrophes and punctuation, tokenizes it,
// and detects variant words.
func Normalize(s string) Query {
	folded := strings.ToLower(fold(s))
	folded = droppedGTail.ReplaceAllString(folded, "${1}ing$2")
	tokens := strings.FieldsFunc(stripPunct(folded), unicode.IsSpace)
	return Query{Raw: s, Tokens: tokens, Variants: DetectVariants(tokens)}
}

// fold applies compatibility decomposition (full-width forms, ligatures) and drops accents on
// Latin, Greek, and Cyrillic letters. Marks on other scripts (e.g. Devanagari vowel signs,
// Japanese dakuten) carry meaning and are kept.
func fold(s string) string {
	var b strings.Builder
	dropMarks := false
	for _, r := range norm.NFKD.String(s) {
		if unicode.Is(unicode.Mn, r) {
			if !dropMarks {
				b.WriteRune(r)
			}
			continue
		}
		dropMarks = unicode.In(r, unicode.Latin, unicode.Greek, unicode.Cyrillic)
		b.WriteRune(r)
	}
	return norm.NFC.String(b.String())
}

// stripPunct removes apostrophes and periods outright ("don't" → "dont", "r.e.m." → "rem")
// and turns every other non-letter, non-digit, non-mark rune into a space.
func stripPunct(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\'' || r == '’' || r == '‘' || r == '.':
			return -1
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			return r
		default:
			return ' '
		}
	}, s)
}

// DetectVariants returns the canonical variant words found as whole tokens (or consecutive
// tokens, for multi-word variants) in normalized tokens, each at most once.
func DetectVariants(tokens []string) []string {
	var found []string
	for _, v := range variantWords {
		if containsPhrase(tokens, strings.Fields(v)) {
			if a, ok := variantAliases[v]; ok {
				v = a
			}
			if slices.Contains(found, v) {
				continue
			}
			found = append(found, v)
		}
	}
	return found
}

func containsPhrase(tokens, phrase []string) bool {
	for i := 0; i+len(phrase) <= len(tokens); i++ {
		match := true
		for j, w := range phrase {
			if tokens[i+j] != w {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}
