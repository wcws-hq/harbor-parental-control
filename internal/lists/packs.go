package lists

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// What a keyword pack does for a child.
const (
	ModeOff   = "off"   // the words are ignored
	ModeAlert = "alert" // a search containing one of the words alerts the parent
	ModeBlock = "block" // the search is blocked, and the parent is alerted too
)

// PacksVersion is raised whenever the pack files change, so the app can tell
// the parent that the word lists were updated.
const PacksVersion = 1

// Pack is a curated set of search words about one subject. The words live in
// packs/<ID>.txt, one word or short phrase per line, lowercase.
type Pack struct {
	ID          string
	Label       string
	Description string
	Default     string // mode a child starts with
	AlertOnly   bool   // the pack can be off or alert but never block
}

// Allows reports whether mode is a valid choice for this pack.
func (p Pack) Allows(mode string) bool {
	return ValidMode(mode) && !(p.AlertOnly && mode == ModeBlock)
}

// Packs is the fixed, ordered set shown in the app.
var Packs = []Pack{
	{"sexual", "Sexual content", "Explicit sexual words and searches for pornography.", ModeBlock, false},
	{"violence", "Violence", "Gore, graphic violence and searches about hurting people.", ModeAlert, false},
	{"self-harm", "Self-harm", "Suicide, self-harm and eating disorders. Always alerts you, never blocks, so a child can still look for help.", ModeAlert, true},
	{"drugs", "Drugs and vaping", "Drug names, vaping and phrases about buying or using them.", ModeAlert, false},
	{"weapons", "Weapons", "Buying or making guns, bombs and other weapons.", ModeAlert, false},
	{"hate", "Hate", "Slurs and hate-group terms.", ModeAlert, false},
	{"bullying", "Bullying", "Searches about bullying someone or being bullied.", ModeAlert, false},
	{"strangers", "Strangers and grooming", "Secrecy, requests for pictures and meeting people from the internet.", ModeAlert, false},
	{"bypass", "Getting around controls", "VPNs, proxies and ways to hide activity or switch off protection.", ModeBlock, false},
	{"gambling", "Gambling", "Casinos, betting and gambling sites.", ModeBlock, false},
}

//go:embed packs/*.txt
var packFS embed.FS

var packWords = sync.OnceValue(func() map[string][]string {
	out := make(map[string][]string, len(Packs))
	for _, p := range Packs {
		raw, err := packFS.ReadFile(path.Join("packs", p.ID+".txt"))
		if err != nil {
			panic("lists: cannot read embedded pack " + p.ID + ": " + err.Error())
		}
		words := dataLines(string(raw))
		slices.Sort(words)
		out[p.ID] = slices.Compact(words)
	}
	return out
})

// PackByID returns the pack with that id.
func PackByID(id string) (Pack, bool) {
	for _, p := range Packs {
		if p.ID == id {
			return p, true
		}
	}
	return Pack{}, false
}

// PackWords returns the built-in words of a pack, sorted. The slice is a copy.
func PackWords(id string) []string {
	return slices.Clone(packWords()[id])
}

// ValidMode reports whether m is one of the three pack modes.
func ValidMode(m string) bool {
	return m == ModeOff || m == ModeAlert || m == ModeBlock
}

// DefaultModes is the mode of every pack for a child that has not chosen yet.
func DefaultModes() map[string]string {
	out := make(map[string]string, len(Packs))
	for _, p := range Packs {
		out[p.ID] = p.Default
	}
	return out
}

// PacksDigest identifies the exact content of all packs and their version.
// It changes when a pack file or the version changes.
func PacksDigest() string {
	h := sha256.New()
	h.Write([]byte(strconv.Itoa(PacksVersion)))
	words := packWords()
	for _, p := range Packs {
		h.Write([]byte("\n" + p.ID + "\n" + strings.Join(words[p.ID], "\n")))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// dataLines returns the lines of a text file without blanks and "#" comments.
func dataLines(raw string) []string {
	var out []string
	for line := range strings.Lines(raw) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	return out
}
