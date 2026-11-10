package lists

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"harbor/internal/policy"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"hosts 0.0.0.0", "0.0.0.0 ads.example.com\n", []string{"ads.example.com"}},
		{"hosts 127.0.0.1", "127.0.0.1\tads.example.com\n", []string{"ads.example.com"}},
		{"hosts several names on a line", "0.0.0.0 a.example.com b.example.org\n", []string{"a.example.com", "b.example.org"}},
		{"hosts ipv6", "::1 ip6-localhost\n:: a.example.com\n", []string{"a.example.com"}},
		{"plain domain", "example.com\nwww.example.net\n", []string{"example.com", "www.example.net"}},
		{"adblock", "||ads.example.com^\n||tracker.example.org^$third-party\n||bare.example.net\n", []string{"ads.example.com", "bare.example.net", "tracker.example.org"}},
		{"adblock paths ports wildcards and exceptions", "||example.com/ads/\n||example.com:8080^\n||*.example.com^\n@@||ok.example.com^\nexample.com##.banner\n|http://x.example.com|\n", nil},
		{"comments", "# comment\n! adblock comment\n[Adblock Plus 2.0]\n0.0.0.0 a.example.com # trailing\nb.example.com\t# tab comment\n   # indented\n", []string{"a.example.com", "b.example.com"}},
		{"ips and localhost", "127.0.0.1 localhost\n127.0.0.1 localhost.localdomain\n0.0.0.0 0.0.0.0\n255.255.255.255 broadcasthost\n192.168.1.10\n1.1.1.1\n2001:db8::1\nlocalhost\n", nil},
		{"uppercase", "0.0.0.0 ADS.Example.COM\nEXAMPLE.org\n", []string{"ads.example.com", "example.org"}},
		{"trailing dots", "example.com.\n0.0.0.0 ads.example.org.\n", []string{"ads.example.org", "example.com"}},
		{"duplicates and sorting", "b.example.com\na.example.com\nB.EXAMPLE.COM\nb.example.com.\n", []string{"a.example.com", "b.example.com"}},
		{"crlf and bom", "\xef\xbb\xbfexample.com\r\n0.0.0.0 ads.example.net\r\n", []string{"ads.example.net", "example.com"}},
		{"no final newline", "example.com\nlast.example.org", []string{"example.com", "last.example.org"}},
		{"idn is dropped, punycode kept", "bücher.example\nxn--bcher-kva.example\n0.0.0.0 münchen.de\n", []string{"xn--bcher-kva.example"}},
		{"invalid names", "-bad.example.com\nbad-.example.com\nbad..example.com\n.leading.example.com\nspace in.example.com\nun/der.example.com\nname@example.com\nhttp://example.com\nexample.com:80\nexample.c\nexample.123\n*.example.com\n", nil},
		{"underscore and digits", "_dmarc.example.com\n123.example.com\nxn--80ak6aa92e.com\n", []string{"123.example.com", "_dmarc.example.com", "xn--80ak6aa92e.com"}},
		{"label length", strings.Repeat("a", 63) + ".com\n" + strings.Repeat("a", 64) + ".com\n", []string{strings.Repeat("a", 63) + ".com"}},
		{"name length", strings.Repeat("a.", 125) + "com\n" + strings.Repeat("a.", 126) + "com\n", []string{strings.Repeat("a.", 125) + "com"}},
		{"two fields without ip", "example.com extra.example.com\n", nil},
		{"empty", "", nil},
		{"blank lines", "\n\n  \n\t\n", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(strings.NewReader(tc.in))
			if err != nil {
				t.Fatal(err)
			}
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestParseLongLineIsSkipped(t *testing.T) {
	in := "before.example.com\n" + strings.Repeat("x", 1<<20) + ".example.com\nafter.example.com\n"
	got, err := Parse(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"after.example.com", "before.example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestParseLargeInput(t *testing.T) {
	const n = 1_000_000
	var buf bytes.Buffer
	buf.WriteString("# synthetic list\n")
	for i := range n {
		fmt.Fprintf(&buf, "0.0.0.0 host%d.sub%d.example.com\n", i, i%1000)
	}
	start := time.Now()
	got, err := Parse(&buf)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n {
		t.Fatalf("got %d domains, want %d", len(got), n)
	}
	if !slices.IsSorted(got) {
		t.Fatal("result is not sorted")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("parsing %d lines took %v", n, elapsed)
	}
}

func TestCompile(t *testing.T) {
	a := []string{"b.example.com", "a.example.com", "c.example.org"}
	b := []string{"c.example.org", "A.Example.com.", "b.example.com", "a.example.com"}

	bytesA, hashA, countA := Compile(a)
	bytesB, hashB, countB := Compile(b)
	if hashA != hashB || !bytes.Equal(bytesA, bytesB) {
		t.Fatal("hash and bytes must not depend on order or duplicates")
	}
	if countA != 3 || countB != 3 {
		t.Fatalf("counts %d %d, want 3", countA, countB)
	}
	if len(hashA) != 16 || strings.Trim(hashA, "0123456789abcdef") != "" {
		t.Fatalf("hash %q is not 16 hex characters", hashA)
	}
	if len(bytesA) != 3*8 {
		t.Fatalf("got %d bytes, want 24", len(bytesA))
	}
	if !policy.HashSetFromBytes(bytesA).Match("www.a.example.com") {
		t.Fatal("compiled set does not match a listed domain")
	}
	_, hashC, _ := Compile([]string{"a.example.com"})
	if hashC == hashA {
		t.Fatal("different sets must have different hashes")
	}
	empty, hashE, countE := Compile(nil)
	if len(empty) != 0 || countE != 0 || len(hashE) != 16 {
		t.Fatalf("empty set: %d bytes, hash %q, count %d", len(empty), hashE, countE)
	}
}

func TestCategories(t *testing.T) {
	want := []string{"adult", "gambling", "drugs", "malware", "proxy-vpn", "social", "games", "video", "chat"}
	var got []string
	for _, c := range Categories {
		got = append(got, c.Name)
		if c.Label == "" || c.Description == "" {
			t.Errorf("category %s needs a label and a description", c.Name)
		}
		if strings.ContainsAny(c.Label+c.Description, "\u2014\u2013") {
			t.Errorf("category %s text must not contain dashes used as punctuation", c.Name)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("categories %v, want %v", got, want)
	}
}

func TestBuiltin(t *testing.T) {
	b := Builtin()
	minimum := map[string]int{
		"adult": 80, "gambling": 40, "drugs": 20, "malware": 5, "proxy-vpn": 40,
		"social": 30, "games": 30, "video": 25, "chat": 25,
	}
	if len(b) != len(Categories) {
		t.Fatalf("%d builtin lists for %d categories", len(b), len(Categories))
	}
	for _, c := range Categories {
		domains := b[c.Name]
		if len(domains) < minimum[c.Name] {
			t.Errorf("%s has %d domains, want at least %d", c.Name, len(domains), minimum[c.Name])
		}
		parsed, err := Parse(strings.NewReader(strings.Join(domains, "\n")))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(parsed, domains) {
			t.Errorf("%s: entries are not valid, sorted and unique domains", c.Name)
		}
		for _, d := range domains {
			if d != policy.Normalize(d) {
				t.Errorf("%s: %q is not normalized", c.Name, d)
			}
		}
	}

	must := map[string][]string{
		"adult":    {"pornhub.com", "xvideos.com", "chaturbate.com", "onlyfans.com"},
		"gambling": {"bet365.com", "draftkings.com", "pokerstars.com"},
		"proxy-vpn": {"torproject.org", "hide.me", "nordvpn.com", "protonvpn.com", "proxysite.com", "croxyproxy.com", "hidemyass.com",
			"translate.goog", "translate.google.com", "translate.googleusercontent.com", "webcache.googleusercontent.com",
			"web.archive.org", "archive.ph", "archive.is", "archive.today", "tor2web.org", "webproxy.to", "4everproxy.com"},
		"social": {"tiktok.com", "instagram.com", "facebook.com", "snapchat.com", "x.com", "twitter.com", "reddit.com", "discord.com", "whatsapp.com", "telegram.org", "pinterest.com", "tumblr.com", "threads.net", "bereal.com"},
		"games":  {"roblox.com", "epicgames.com", "minecraft.net", "steampowered.com", "twitch.tv", "itch.io", "miniclip.com", "poki.com", "crazygames.com", "friv.com", "y8.com"},
		"video":  {"youtube.com", "youtu.be", "ytimg.com", "googlevideo.com", "netflix.com", "hulu.com", "disneyplus.com", "primevideo.com", "vimeo.com", "dailymotion.com"},
		"chat":   {"discord.com", "whatsapp.com", "telegram.org", "omegle.com", "chatroulette.com", "ometv.tv", "emeraldchat.com", "kik.com"},
	}
	for cat, domains := range must {
		for _, d := range domains {
			if !slices.Contains(b[cat], d) {
				t.Errorf("%s is missing %s", cat, d)
			}
		}
	}

	b["adult"][0] = "changed.example.com"
	delete(b, "chat")
	again := Builtin()
	if again["adult"][0] == "changed.example.com" || len(again["chat"]) == 0 {
		t.Fatal("Builtin must return copies")
	}
}

func TestPresets(t *testing.T) {
	names := map[string]bool{}
	for _, c := range Categories {
		names[c.Name] = true
	}
	seen := map[string]bool{}
	for _, p := range Presets {
		if !names[p.Category] {
			t.Errorf("preset %q has unknown category %q", p.Label, p.Category)
		}
		if p.Label == "" || p.Description == "" {
			t.Errorf("preset %q needs a label and a description", p.URL)
		}
		if !strings.HasPrefix(p.URL, "https://blocklistproject.github.io/Lists/") || !strings.HasSuffix(p.URL, ".txt") {
			t.Errorf("preset %q has an unexpected address %q", p.Label, p.URL)
		}
		if seen[p.URL] {
			t.Errorf("duplicate preset address %q", p.URL)
		}
		seen[p.URL] = true
	}
}
