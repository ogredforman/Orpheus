package search

import (
	"slices"
	"strings"
	"testing"
)

func TestNormalizeTokens(t *testing.T) {
	tests := []struct {
		name, in, want string // want is tokens joined by one space
	}{
		{"apostrophe", "Don't Stop", "dont stop"},
		{"curly apostrophe", "Don’t Stop", "dont stop"},
		{"dropped g", "Don't Stop Believin'", "dont stop believing"},
		{"dropped g curly mid-query", "Rockin’ Robin", "rocking robin"},
		{"dropped g before punctuation", "Livin', on a Prayer", "living on a prayer"},
		{"full form unchanged", "Don't Stop Believing", "dont stop believing"},
		{"no apostrophe no change", "believin", "believin"},
		{"in' needs a letter before", "'in' the end", "in the end"},
		{"accent", "Beyoncé", "beyonce"},
		{"accents mixed", "Sigur Rós – Hoppípolla", "sigur ros hoppipolla"},
		{"umlaut", "Motörhead", "motorhead"},
		{"cyrillic accent", "Ёлка", "елка"},
		{"full-width", "ＡＢＢＡ", "abba"},
		{"ligature", "ﬁre", "fire"},
		{"japanese keeps dakuten", "ガ", "ガ"},
		{"devanagari kept", "दिल", "दिल"},
		{"periods joined", "R.E.M.", "rem"},
		{"slash splits", "AC/DC", "ac dc"},
		{"hyphen splits", "sped-up", "sped up"},
		{"brackets and punctuation", "Song (feat. X) [Official]!!", "song feat x official"},
		{"whitespace collapsed", "  a \t b\n", "a b"},
		{"empty", "", ""},
		{"only punctuation", "?!-", ""},
		{"digits kept", "Blink-182", "blink 182"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			q := Normalize(tt.in)
			if got := strings.Join(q.Tokens, " "); got != tt.want {
				t.Errorf("Normalize(%q).Tokens = %q, want %q", tt.in, got, tt.want)
			}
			if q.Raw != tt.in {
				t.Errorf("Raw = %q, want %q", q.Raw, tt.in)
			}
		})
	}
}

func TestNormalizeVariants(t *testing.T) {
	tests := []struct {
		in   string
		want []string
	}{
		{"song live", []string{"live"}},
		{"song (Remix)", []string{"remix"}},
		{"song cover", []string{"cover"}},
		{"song ACOUSTIC", []string{"acoustic"}},
		{"song karaoke", []string{"karaoke"}},
		{"song sped up", []string{"sped up"}},
		{"song sped-up", []string{"sped up"}},
		{"song slowed + reverb", []string{"slowed"}},
		{"song nightcore", []string{"nightcore"}},
		{"song instrumental", []string{"instrumental"}},
		{"live remix live", []string{"live", "remix"}},
		{"Stayin' Alive", nil},
		{"discover oliver", nil},
		{"sped", nil},
		{"up sped", nil},
		{"remixes", nil},
		{"", nil},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			if got := Normalize(tt.in).Variants; !slices.Equal(got, tt.want) {
				t.Errorf("Normalize(%q).Variants = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
