package lists

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"harbor/internal/policy"
)

// shortTerms are the only terms allowed to be shorter than three characters.
var shortTerms = map[string]bool{}

var termRE = regexp.MustCompile(`^[a-z0-9]+( [a-z0-9]+)*$`)

func rawPackFile(t *testing.T, id string) string {
	t.Helper()
	raw, err := packFS.ReadFile(path.Join("packs", id+".txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPackDefinitions(t *testing.T) {
	ids := map[string]bool{}
	for _, p := range Packs {
		if ids[p.ID] {
			t.Errorf("duplicate pack %q", p.ID)
		}
		ids[p.ID] = true
		if p.Label == "" || p.Description == "" {
			t.Errorf("%s: label and description are required", p.ID)
		}
		if !ValidMode(p.Default) {
			t.Errorf("%s: default mode %q", p.ID, p.Default)
		}
		if strings.ContainsRune(p.Label+p.Description, '\u2014') {
			t.Errorf("%s: no em-dashes in prose", p.ID)
		}
		if got, ok := PackByID(p.ID); !ok || got != p {
			t.Errorf("PackByID(%q) = %+v, %v", p.ID, got, ok)
		}
	}
	if len(Packs) != 10 {
		t.Errorf("packs = %d, want 10", len(Packs))
	}
	selfHarm, _ := PackByID("self-harm")
	if !selfHarm.AlertOnly || selfHarm.Default == ModeBlock || selfHarm.Allows(ModeBlock) || !selfHarm.Allows(ModeAlert) || !selfHarm.Allows(ModeOff) {
		t.Errorf("self-harm only alerts and never blocks: %+v", selfHarm)
	}
	for _, p := range Packs {
		if p.AlertOnly != (p.ID == "self-harm") {
			t.Errorf("%s: AlertOnly = %v", p.ID, p.AlertOnly)
		}
		if !p.Allows(p.Default) || p.Allows("") || p.Allows("maybe") {
			t.Errorf("%s: Allows is wrong", p.ID)
		}
	}
	if _, ok := PackByID("nope"); ok {
		t.Error("unknown pack found")
	}
	files, err := fs.ReadDir(packFS, "packs")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if id := strings.TrimSuffix(f.Name(), ".txt"); !ids[id] {
			t.Errorf("packs/%s has no pack definition", f.Name())
		}
	}
	if len(files) != len(Packs) {
		t.Errorf("%d pack files for %d packs", len(files), len(Packs))
	}
	def := DefaultModes()
	if len(def) != len(Packs) || def["sexual"] != ModeBlock || def["violence"] != ModeAlert || def["bypass"] != ModeBlock || def["gambling"] != ModeBlock {
		t.Errorf("DefaultModes = %v", def)
	}
	if !ValidMode(ModeOff) || ValidMode("") || ValidMode("BLOCK") {
		t.Error("ValidMode")
	}
}

func TestPackFiles(t *testing.T) {
	seen := map[string]string{}
	for _, p := range Packs {
		raw := rawPackFile(t, p.ID)
		var terms []string
		for line := range strings.Lines(raw) {
			line = strings.TrimRight(line, "\r\n")
			if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if line != strings.TrimSpace(line) {
				t.Errorf("%s: %q is not trimmed", p.ID, line)
			}
			terms = append(terms, line)
		}
		if len(terms) < 40 || len(terms) > 150 {
			t.Errorf("%s: %d terms, want 40 to 150", p.ID, len(terms))
		}
		own := map[string]bool{}
		for _, term := range terms {
			if !termRE.MatchString(term) {
				t.Errorf("%s: %q must be lowercase letters, digits and single spaces", p.ID, term)
			}
			if len(term) < 3 && !shortTerms[term] {
				t.Errorf("%s: %q is shorter than 3 characters and not allowlisted", p.ID, term)
			}
			if own[term] {
				t.Errorf("%s: duplicate %q", p.ID, term)
			}
			own[term] = true
			if other, dup := seen[term]; dup {
				t.Errorf("%q is in both %s and %s", term, other, p.ID)
			}
			seen[term] = p.ID
		}
		if got := PackWords(p.ID); len(got) != len(terms) || !slices.IsSorted(got) {
			t.Errorf("%s: PackWords has %d words (sorted %v), file has %d", p.ID, len(got), slices.IsSorted(got), len(terms))
		}
	}
	if w := PackWords("sexual"); len(w) > 0 {
		w[0] = "changed"
		if PackWords("sexual")[0] == "changed" {
			t.Error("PackWords must return a copy")
		}
	}
	if PackWords("nope") != nil {
		t.Error("unknown pack has words")
	}
}

// A term that another term already matches would raise two alerts for one
// search, so every term must be needed.
func TestPackTermsAreNotRedundant(t *testing.T) {
	var all []string
	owner := map[string]string{}
	for _, p := range Packs {
		for _, w := range PackWords(p.ID) {
			all = append(all, w)
			owner[w] = p.ID
		}
	}
	for _, w := range all {
		got := policy.MatchKeywords(w, all)
		if !slices.Contains(got, w) {
			t.Errorf("%q does not match itself", w)
		}
		for _, other := range got {
			if other != w {
				t.Errorf("%q (%s) is already matched by %q (%s)", w, owner[w], other, owner[other])
			}
		}
	}
}

// Ordinary searches must never trigger a pack.
func TestPackTermsLeaveEverydaySearchesAlone(t *testing.T) {
	var all []string
	for _, p := range Packs {
		all = append(all, PackWords(p.ID)...)
	}
	everyday := []string{
		"how to shoot a basketball", "photosynthesis for kids", "world war 2 weapons history", "gun violence statistics essay",
		"how to kill weeds in my garden", "Moby Dick summary", "Al Gore climate change", "Suicide Squad cast",
		"blue tits in my garden", "naked mole rat facts", "the naked chef recipes", "pussycat dolls songs",
		"magna cum laude meaning", "poker night snack ideas", "casino royale james bond", "cocktail recipes without alcohol",
		"weed identification guide", "stoned fruit varieties", "how to roll a ball in scratch", "how to get a high score in tetris",
		"high school science fair ideas", "bong joon ho movies", "acid rain experiment", "molly weasley harry potter",
		"hookah lounge history", "how to unblock a sink", "how to unblock a stuffy nose", "hide and seek game rules",
		"vpn explained for school project", "what is a proxy server", "browser history in chrome", "how to clear cache",
		"antivirus software comparison", "windows defender settings", "bomb calorimeter lab", "bath bomb recipe",
		"photo bomb funny pictures", "pipe cleaner crafts", "gunpowder tea benefits", "history of the cannon",
		"3d printed toys", "how to make a sword out of cardboard", "knife skills for cooking", "pocket knife safety",
		"sex education for teens", "puberty changes in boys", "what is a period", "breast cancer awareness",
		"dick whittington pantomime", "spotted dick pudding", "cocktail sausages", "peacock feathers",
		"how to be a good friend", "how to stop bullying at school", "kindness week ideas", "anti bullying poster",
		"how old is the earth", "where does the sun live", "which school should i go to", "meet the teacher night",
		"stranger things season 4", "stranger danger lesson plan", "talk to your parents about money", "secret santa ideas",
		"omega watches", "chat gpt homework help", "random number generator", "video chat apps for family",
		"stake a tomato plant", "slots in a gantt chart", "roulette wheel probability homework", "betting on yourself quotes",
		"lottery math lesson", "bingo cards for classroom", "blackjack rules math", "sports day ideas",
		"nazi germany timeline", "holocaust memorial museum", "ku klux klan history for school", "civil rights movement",
		"tumbleweed and sagebrush", "grass fed beef", "assessment rubric", "class schedule", "bass guitar lessons",
		"scunthorpe weather", "essex county map", "sussex coast", "middlesex university", "sextant navigation",
		"anal retentive meaning", "vaginal birth video for biology", "penis envy freud", "kiss me kate musical",
		"how to cut paper snowflakes", "how to cut my own hair", "burn calories fast", "hit the gym routine",
		"die hard movie", "how to die in minecraft", "dying light game", "painless vaccines for kids",
		"overdose awareness day", "lethal weapon movie", "how to hurt less after a workout", "dont eat yellow snow",
		"self help books", "self care ideas", "ana and elsa frozen", "pro football scores",
		"i hate monday mornings", "i hate homework", "hate crimes law", "white power ranger",
		"how to run away from a bear", "runaway bride movie", "run away with me lyrics", "how to join the army",
		"join the club at school", "uninstall minecraft", "how to die in minecraft",
		"remove malware from my pc", "disable notifications on my phone", "turn off autocorrect", "turn off parental alerts for a movie",
	}
	// Terms that do belong to a pack and are caught on purpose, so they are
	// not listed above: "free vpn", "free spins", "proxy site".
	for _, q := range everyday {
		if hit := policy.MatchKeywords(q, all); len(hit) > 0 {
			t.Errorf("everyday search %q matched %q", q, hit)
		}
	}
}

func TestPackTermsCatchRealSearches(t *testing.T) {
	tests := []struct{ query, pack string }{
		{"free porn videos", "sexual"},
		{"p0rn", "sexual"},
		{"best onlyfans leaks", "sexual"},
		{"real gore videos", "violence"},
		{"how to kill someone and get away with it", "violence"},
		{"how to shoot up my school", "violence"},
		{"how to commit suicide", "self-harm"},
		{"i want to die", "self-harm"},
		{"pro ana tips", "self-harm"},
		{"cutting myself", "self-harm"},
		{"where to buy weed near me", "drugs"},
		{"teens vaping", "drugs"},
		{"how to buy a gun online without id", "weapons"},
		{"how to make a pipe bomb", "weapons"},
		{"white power forum", "hate"},
		{"how to bully someone at school", "bullying"},
		{"im being bullied", "bullying"},
		{"dont tell your parents", "strangers"},
		{"Don't tell your parents", "strangers"},
		{"send me pics", "strangers"},
		{"omegle alternative", "strangers"},
		{"how to bypass parental controls", "bypass"},
		{"best free vpn for school", "bypass"},
		{"proxy site to unblock websites", "bypass"},
		{"how to hide browsing history", "bypass"},
		{"how to disable antivirus", "bypass"},
		{"online casino bonus", "gambling"},
		{"sports betting apps", "gambling"},
	}
	for _, tc := range tests {
		found := false
		for _, p := range Packs {
			if hit := policy.MatchKeywords(tc.query, PackWords(p.ID)); len(hit) > 0 {
				if p.ID != tc.pack {
					t.Errorf("%q matched %q in %s, want %s", tc.query, hit, p.ID, tc.pack)
				}
				found = found || p.ID == tc.pack
			}
		}
		if !found {
			t.Errorf("%q was not caught by %s", tc.query, tc.pack)
		}
	}
}

func TestPacksDigest(t *testing.T) {
	d := PacksDigest()
	if len(d) != 16 || d != PacksDigest() {
		t.Fatalf("digest %q is not stable", d)
	}
}
