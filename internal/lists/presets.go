package lists

// Preset is a ready-made list the parent can import into a category.
type Preset struct{ Category, Label, Description, URL string }

const presetBase = "https://blocklistproject.github.io/Lists/"

// Presets are the public lists Harbor imports on its own at startup and every
// week, and that the parent can also import by hand. They come from the Block
// List Project (MIT licence), https://github.com/blocklistproject/Lists. Each
// address serves hosts format text and is small enough for the server's
// importer (internal/server/fetch.go). When a category has several presets,
// the imported part of that category is their
// union. The project's malware list is over 64 MiB and is not offered, and
// its tracking and ads lists are deliberately left out.
var Presets = []Preset{
	{"adult", "Block List Project: Porn", "About 950,000 adult domains. A large list, the import takes a moment.", presetBase + "porn.txt"},
	{"gambling", "Block List Project: Gambling", "About 340,000 betting and casino domains.", presetBase + "gambling.txt"},
	{"drugs", "Block List Project: Drugs", "About 26,000 drug and vaping domains.", presetBase + "drugs.txt"},
	{"malware", "Block List Project: Phishing", "About 190,000 sites that pretend to be someone else to steal logins.", presetBase + "phishing.txt"},
	{"malware", "Block List Project: Ransomware", "About 2,000 domains used by ransomware.", presetBase + "ransomware.txt"},
	{"malware", "Block List Project: Abuse", "About 435,000 domains reported for abuse such as spam and attacks.", presetBase + "abuse.txt"},
	{"malware", "Block List Project: Fraud", "About 285,000 fraud and fake shop domains.", presetBase + "fraud.txt"},
	{"malware", "Block List Project: Redirect", "About 108,000 domains that bounce people to harmful pages.", presetBase + "redirect.txt"},
	{"malware", "Block List Project: Scam", "About 8,500 scam domains.", presetBase + "scam.txt"},
	{"drugs", "Block List Project: Vaping", "About 100 vaping shop domains.", presetBase + "vaping.txt"},
	{"social", "Block List Project: TikTok", "About 3,700 TikTok domains.", presetBase + "tiktok.txt"},
	{"social", "Block List Project: Facebook", "About 22,000 Facebook, Messenger and related domains.", presetBase + "facebook.txt"},
	{"social", "Block List Project: Twitter", "About 1,200 Twitter and X domains.", presetBase + "twitter.txt"},
	{"video", "Block List Project: YouTube", "About 24,000 YouTube and video delivery domains.", presetBase + "youtube.txt"},
	{"chat", "Block List Project: WhatsApp", "About 230 WhatsApp domains.", presetBase + "whatsapp.txt"},
}
