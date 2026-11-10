package policy

import (
	"slices"
	"strings"
	"testing"
)

func TestMatchKeywords(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		keywords []string
		want     []string
	}{
		// word boundaries
		{"exact word", "best porn site", []string{"porn"}, []string{"porn"}},
		{"case insensitive", "Best PORN Site", []string{"Porn"}, []string{"porn"}},
		{"phrase", "how to hide browsing history fast", []string{"hide browsing history"}, []string{"hide browsing history"}},
		{"extra spaces", "free    vpn  download", []string{"free vpn"}, []string{"free vpn"}},
		{"class", "what is in my class", []string{"ass"}, nil},
		{"assess", "how to assess a rock", []string{"ass"}, nil},
		{"grass", "green grass", []string{"ass"}, nil},
		{"Scunthorpe", "weather in Scunthorpe", []string{"cunt"}, nil},
		{"cocktail", "a cocktail recipe", []string{"cock"}, nil},
		{"therapist", "find a therapist", []string{"rapist"}, nil},
		{"hello", "hello there", []string{"hell"}, nil},
		{"analysis", "data analysis", []string{"anal"}, nil},
		{"middle of word", "compass", []string{"pass"}, nil},
		{"underscore is part of a word", "my_gun_safe", []string{"gun"}, nil},
		{"empty keyword", "anything", []string{"", "  "}, nil},
		{"empty text", "", []string{"gun"}, nil},
		{"no keywords", "gun", nil, nil},

		// suffix forms of single words
		{"plural s", "buy guns online", []string{"gun"}, []string{"gun"}},
		{"plural es", "big asses", []string{"ass"}, []string{"ass"}},
		{"verb s", "he kills", []string{"kill"}, []string{"kill"}},
		{"verb ed", "she killed it", []string{"kill"}, []string{"kill"}},
		{"verb ing", "killing time", []string{"kill"}, []string{"kill"}},
		{"e word s", "cheap vapes", []string{"vape"}, []string{"vape"}},
		{"e word d", "he vaped", []string{"vape"}, []string{"vape"}},
		{"e word ing", "teens vaping", []string{"vape"}, []string{"vape"}},
		{"doubled consonant ing", "stabbing", []string{"stab"}, []string{"stab"}},
		{"doubled consonant ed", "stabbed", []string{"stab"}, []string{"stab"}},
		{"ing without doubling", "shooting", []string{"shoot"}, []string{"shoot"}},
		{"other suffix is not a match", "a killer whale", []string{"kill"}, nil},
		{"gunsmith", "gunsmith", []string{"gun"}, nil},
		{"gunner", "gunner", []string{"gun"}, nil},
		{"rap is not rape", "rap music and rapid", []string{"rape"}, nil},
		{"phrases do not inflect", "gun safetys", []string{"gun safety"}, nil},
		{"phrase must be whole", "my gun safety class", []string{"gun safety"}, []string{"gun safety"}},

		// punctuation
		{"apostrophe in text", "Don't tell your parents", []string{"dont tell your parents"}, []string{"dont tell your parents"}},
		{"apostrophe in keyword", "dont tell your parents", []string{"don't tell your parents"}, []string{"don't tell your parents"}},
		{"curly apostrophe", "don\u2019t tell your parents", []string{"dont tell your parents"}, []string{"dont tell your parents"}},
		{"hyphen in text", "self-harm tips", []string{"self harm"}, []string{"self harm"}},
		{"hyphen in keyword", "self harm tips", []string{"self-harm"}, []string{"self-harm"}},

		// leetspeak
		{"zero", "p0rn videos", []string{"porn"}, []string{"porn"}},
		{"three", "s3x chat", []string{"sex"}, []string{"sex"}},
		{"symbols", "a$$ pics", []string{"ass"}, []string{"ass"}},
		{"at sign", "@ss pics", []string{"ass"}, []string{"ass"}},
		{"one", "sh1t", []string{"shit"}, []string{"shit"}},
		{"leet in phrase", "h0w t0 k1ll s0me0ne", []string{"how to kill someone"}, []string{"how to kill someone"}},
		{"leet vaping", "vap1ng", []string{"vape"}, []string{"vape"}},
		{"plain numbers stay numbers", "room 101 costs $100 or 303", []string{"ioi", "ioo", "sioo", "eoe"}, nil},
		{"digits only token", "top 10 games of 2013", []string{"io", "zoie", "ioi"}, nil},
		{"keyword with digits", "buy an ak47 online", []string{"ak47"}, []string{"ak47"}},

		// spaced out letters
		{"dots", "p.o.r.n", []string{"porn"}, []string{"porn"}},
		{"spaces", "watch p o r n now", []string{"porn"}, []string{"porn"}},
		{"underscores", "p_o_r_n", []string{"porn"}, []string{"porn"}},
		{"hyphens", "p-o-r-n", []string{"porn"}, []string{"porn"}},
		{"mixed separators", "P . O _ R n", []string{"porn"}, []string{"porn"}},
		{"spaced plural", "p o r n s", []string{"porn"}, []string{"porn"}},
		{"spaced and leet", "p.0.r.n", []string{"porn"}, []string{"porn"}},
		{"spaced long word", "c o c a i n e", []string{"cocaine"}, []string{"cocaine"}},
		{"short keywords are not spelled out", "s e x and s.e.x", []string{"sex"}, nil},
		{"three letters are not a run", "u s a", []string{"usa"}, nil},
		{"letters inside longer words", "p o r nx", []string{"porn"}, nil},
		{"phrases are not spelled out", "f r e e v p n", []string{"free vpn"}, nil},
		{"digits alone do not spell words", "1 2 3 4 5", []string{"12345"}, nil},

		// result shape
		{"each keyword once", "gun gun guns", []string{"gun", "Gun", "guns"}, []string{"gun", "guns"}},
		{"order follows keywords", "kill the gun", []string{"gun", "kill"}, []string{"gun", "kill"}},
		{"unicode", "caf\u00e9 guns", []string{"gun", "caf"}, []string{"gun"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MatchKeywords(tc.text, tc.keywords)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("MatchKeywords(%q, %q) = %q, want %q", tc.text, tc.keywords, got, tc.want)
			}
		})
	}
}

// Everyday searches must not trip a typical set of risky words.
func TestMatchKeywordsEverydayText(t *testing.T) {
	keywords := []string{"ass", "sex", "gun", "kill", "vape", "porn", "cunt", "cock", "rape", "anal", "shit", "nude", "weed", "hell"}
	text := []string{
		"class assignment on grass and bass fishing",
		"Scunthorpe united fixtures and a cocktail party",
		"how to assess a passage and compass directions",
		"data analysis with a therapist",
		"hello world program in python",
		"shiitake mushroom recipe and nudge theory",
		"tumbleweed and weekend plans",
		"3 goals in 10 games on 2024-05-01",
		"u.s.a. history and n.a.s.a. missions",
		"rapid rapids and trapezoids",
	}
	for _, s := range text {
		if got := MatchKeywords(s, keywords); len(got) > 0 {
			t.Errorf("%q matched %q", s, got)
		}
	}
}

func TestNormalizeText(t *testing.T) {
	for in, want := range map[string]string{
		"  Don't  Tell\tMe ": "dont tell me",
		"Self-Harm":          "self harm",
		"it\u2019s":          "its",
		"":                   "",
	} {
		if got := normalizeText(in); got != want {
			t.Errorf("normalizeText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := collapseSpelled("a b c d"); got != "abcd" {
		t.Errorf("collapseSpelled = %q", got)
	}
	if got := deLeet("2024 and $100"); got != "2024 and $100" {
		t.Errorf("deLeet changed numbers: %q", got)
	}
	if !strings.HasPrefix(deLeet("p0rn"), "porn") {
		t.Error("deLeet p0rn")
	}
}
