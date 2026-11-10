package policy

import (
	"slices"
	"strings"
)

// MatchKeywords returns the keywords found in text, lowercase and trimmed as
// given in keywords, each at most once.
//
// Matching is case-insensitive and on word boundaries, so "ass" does not match
// "class" or "assess" and "cunt" does not match "Scunthorpe". Apostrophes are
// ignored and hyphens count as spaces on both sides ("don't" equals "dont",
// "self-harm" equals "self harm").
//
// A single-word keyword also matches its plain inflections: s, es, ed, d, ing,
// with the final "e" dropped before "ing" ("vape" finds "vaping") and a final
// consonant doubled ("stab" finds "stabbing"). Phrases only match as written.
//
// Common ways of disguising a word are read through:
//   - Digits and symbols standing in for letters (0 o, 1 i, 3 e, @ a, $ s), but
//     only inside a word that also contains letters, so numbers such as "2024"
//     or "$100" are left alone: "p0rn", "a$$", "s3x".
//   - Letters spaced out one by one ("p.o.r.n", "p o r n", "p_o_r_n"), for
//     single words of four or more letters and runs of at least four letters.
func MatchKeywords(text string, keywords []string) []string {
	if len(keywords) == 0 || text == "" {
		return nil
	}
	forms := readForms(text)
	var out []string
	for _, raw := range keywords {
		k := strings.ToLower(strings.TrimSpace(raw))
		nk := normalizeText(k)
		if nk == "" || slices.Contains(out, k) {
			continue
		}
		if forms.match(nk) {
			out = append(out, k)
		}
	}
	return out
}

// textForms are the readings of one text a keyword is looked for in.
type textForms struct {
	general []string // the text and, when different, its leetspeak reading
	spelled []string // readings with spaced-out letters joined, for long single words
}

func readForms(text string) textForms {
	plain := normalizeText(text)
	f := textForms{general: []string{plain}}
	if l := deLeet(plain); l != plain {
		f.general = append(f.general, l)
	}
	if sp := collapseSpelled(plain); sp != plain {
		f.spelled = append(f.spelled, sp)
		if l := deLeet(sp); l != sp {
			f.spelled = append(f.spelled, l)
		}
	}
	return f
}

// match reports whether the normalized keyword k occurs in any reading.
func (f textForms) match(k string) bool {
	single := !strings.Contains(k, " ")
	for _, s := range f.general {
		if hasKeyword(s, k, single) {
			return true
		}
	}
	if single && letters(k) >= 4 {
		for _, s := range f.spelled {
			if hasKeyword(s, k, true) {
				return true
			}
		}
	}
	return false
}

func letters(s string) int {
	n := 0
	for i := range len(s) {
		if s[i] >= 'a' && s[i] <= 'z' {
			n++
		}
	}
	return n
}

// normalizeText lowercases s, drops apostrophes, turns hyphens into spaces and
// squeezes runs of white space.
func normalizeText(s string) string {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\'', '\u2019':
			return -1
		case '-', '\u2010', '\u2011', '\u2012', '\u2013', '\u2014':
			return ' '
		}
		return r
	}, strings.ToLower(s))
	return strings.Join(strings.Fields(s), " ")
}

var (
	suffixNone  = []string{""}
	suffixBase  = []string{"", "s", "es", "ed", "ing"}
	suffixBaseE = []string{"", "s", "es", "ed", "d", "ing"}
	suffixIng   = []string{"ing"}
	suffixEdIng = []string{"ed", "ing"}
)

// hasKeyword looks for k in s on word boundaries. A single word (inflect) also
// matches its inflected forms.
func hasKeyword(s, k string, inflect bool) bool {
	if !inflect {
		return hasStem(s, k, suffixNone)
	}
	n := len(k)
	endsE := k[n-1] == 'e'
	if endsE {
		if hasStem(s, k, suffixBaseE) {
			return true
		}
		if n >= 4 && hasStem(s, k[:n-1], suffixIng) {
			return true
		}
		return false
	}
	if hasStem(s, k, suffixBase) {
		return true
	}
	return doubles(k) && hasStem(s, k+k[n-1:], suffixEdIng)
}

// doubles reports whether a short word ends in vowel + consonant, the shape
// whose consonant is doubled before "ed" and "ing" (stab, stabbing).
func doubles(k string) bool {
	n := len(k)
	if n < 3 || strings.IndexByte("bdgmnprt", k[n-1]) < 0 {
		return false
	}
	return strings.IndexByte("aeiou", k[n-2]) >= 0 && strings.IndexByte("aeiou", k[n-3]) < 0
}

// hasStem reports whether stem occurs in s at the start of a word, followed
// by one of the suffixes and then the end of that word.
func hasStem(s, stem string, suffixes []string) bool {
	for from := 0; from < len(s); {
		i := strings.Index(s[from:], stem)
		if i < 0 {
			return false
		}
		i += from
		if i == 0 || !isWordByte(s[i-1]) {
			j := i + len(stem)
			e := j
			for e < len(s) && isWordByte(s[e]) {
				e++
			}
			if slices.Contains(suffixes, s[j:e]) {
				return true
			}
		}
		from = i + 1
	}
	return false
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b >= 0x80
}

// isSpellByte is a character that can stand for a letter of a word: ASCII
// letters, digits, the symbols read as letters, and any non-ASCII byte.
func isSpellByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '@' || b == '$' || b >= 0x80
}

func leetLetter(b byte) byte {
	switch b {
	case '0':
		return 'o'
	case '1':
		return 'i'
	case '3':
		return 'e'
	case '@':
		return 'a'
	case '$':
		return 's'
	}
	return 0
}

// deLeet replaces digits and symbols that stand for letters, but only inside a
// run of characters that also holds at least one real letter. The result has
// the same length as s, so word boundaries are unchanged.
func deLeet(s string) string {
	if !strings.ContainsAny(s, "013@$") {
		return s
	}
	var out []byte
	for i := 0; i < len(s); {
		if !isSpellByte(s[i]) || s[i] >= 0x80 {
			i++
			continue
		}
		j, hasLetter, hasSub := i, false, false
		for j < len(s) && isSpellByte(s[j]) && s[j] < 0x80 {
			if s[j] >= 'a' && s[j] <= 'z' {
				hasLetter = true
			} else if leetLetter(s[j]) != 0 {
				hasSub = true
			}
			j++
		}
		if hasLetter && hasSub {
			if out == nil {
				out = []byte(s)
			}
			for k := i; k < j; k++ {
				if l := leetLetter(out[k]); l != 0 {
					out[k] = l
				}
			}
		}
		i = j
	}
	if out == nil {
		return s
	}
	return string(out)
}

func isSpellSep(b byte) bool {
	return b == ' ' || b == '.' || b == '_' || b == '*' || b == '/' || b == '|' || b == '+'
}

// collapseSpelled joins letters that are spaced out one by one: "p . o r_n"
// becomes "porn". A run needs at least four single characters, one of them a
// letter, and must not touch other characters of a word.
func collapseSpelled(s string) string {
	var out []byte
	last := 0
	for i := 0; i < len(s); {
		if i > 0 && isSpellByte(s[i-1]) {
			i++
			continue
		}
		end, joined, ok := spelledRun(s, i)
		if !ok {
			i++
			continue
		}
		if out == nil {
			out = make([]byte, 0, len(s))
		}
		out = append(out, s[last:i]...)
		out = append(out, joined...)
		last, i = end, end
	}
	if out == nil {
		return s
	}
	return string(append(out, s[last:]...))
}

// spelledRun reads single characters separated by separators from position i.
func spelledRun(s string, i int) (end int, joined []byte, ok bool) {
	hasLetter := false
	for j := i; j < len(s) && isSpellByte(s[j]) && (j+1 == len(s) || !isSpellByte(s[j+1])); {
		joined = append(joined, s[j])
		if s[j] >= 'a' && s[j] <= 'z' {
			hasLetter = true
		}
		end = j + 1
		k := end
		for k < len(s) && isSpellSep(s[k]) {
			k++
		}
		if k == end || k == len(s) {
			break
		}
		j = k
	}
	return end, joined, len(joined) >= 4 && hasLetter
}
