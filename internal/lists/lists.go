// Package lists holds the block-list categories, the curated starter lists,
// the one-tap import presets, and the code that reads and compiles domain lists.
package lists

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"harbor/internal/policy"
)

// Category is one kind of site a parent can block or ask about.
type Category struct{ Name, Label, Description string }

// Categories is the fixed, ordered set shown in the app.
var Categories = []Category{
	{"adult", "Adult content", "Pornography, live cam sites and adult creator platforms."},
	{"gambling", "Gambling", "Betting, online casinos, poker and lotteries."},
	{"drugs", "Drugs and vaping", "Cannabis shops and forums, drug sites and vaping brands."},
	{"malware", "Malware and scams", "Harmful sites, scams and tools that track a person's location."},
	{"proxy-vpn", "Proxies and VPNs", "Tools that help get around the filter."},
	{"social", "Social media", "Social networks and short video apps."},
	{"games", "Games", "Online games, game stores and game streaming."},
	{"video", "Video streaming", "YouTube, Netflix and other video sites."},
	{"chat", "Chat and messaging", "Messaging apps and chat with strangers."},
}

//go:embed builtin/*.txt
var builtinFS embed.FS

var builtin = sync.OnceValue(func() map[string][]string {
	files, err := fs.ReadDir(builtinFS, "builtin")
	if err != nil {
		panic("lists: embedded builtin directory missing: " + err.Error())
	}
	out := make(map[string][]string, len(files))
	for _, f := range files {
		raw, err := builtinFS.ReadFile(path.Join("builtin", f.Name()))
		if err != nil {
			panic("lists: cannot read embedded " + f.Name() + ": " + err.Error())
		}
		domains := dataLines(string(raw))
		slices.Sort(domains)
		out[strings.TrimSuffix(f.Name(), ".txt")] = slices.Compact(domains)
	}
	return out
})

// Builtin returns the curated starter domains per category. The map and the
// slices are copies, callers may modify them.
func Builtin() map[string][]string {
	src := builtin()
	out := make(map[string][]string, len(src))
	for name, domains := range src {
		out[name] = slices.Clone(domains)
	}
	return out
}

// Compile builds the agent wire form for a set of domains. The result does not
// depend on the order of the input or on duplicates.
func Compile(domains []string) (b []byte, hash string, count int) {
	set := policy.NewHashSet(domains)
	b = set.Bytes()
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])[:16], set.Len()
}
