package policy

// siblings maps a well-known site to the other domains it needs. A parent who
// blocks, allows, or approves the main domain means the whole service: blocking
// youtube.com also blocks the video servers, thumbnails, short links and the
// embed domain, and approving it lets the videos play.
//
// Only the main domain expands. Listing a sibling such as ytimg.com covers just
// that domain, so allowing a CDN never unlocks the service it belongs to.
var siblings = map[string][]string{
	"youtube.com": {
		"youtu.be", "youtube-nocookie.com", "youtubekids.com", "youtubeeducation.com",
		"ytimg.com", "googlevideo.com", "youtubei.googleapis.com", "youtube.googleapis.com",
		"yt.be",
	},
	"tiktok.com":    {"tiktokcdn.com", "tiktokcdn-us.com", "tiktokv.com", "tiktokv.us", "byteoversea.com", "ibytedtos.com", "muscdn.com"},
	"instagram.com": {"cdninstagram.com", "instagr.am", "ig.me"},
	"facebook.com":  {"fb.com", "fbcdn.net", "fb.me", "fbsbx.com", "messenger.com", "m.me"},
	"twitter.com":   {"x.com", "twimg.com", "t.co", "pscp.tv"},
	"x.com":         {"twitter.com", "twimg.com", "t.co"},
	"snapchat.com":  {"sc-cdn.net", "snap-dev.net", "snapkit.com"},
	"twitch.tv":     {"ttvnw.net", "twitchcdn.net", "jtvnw.net", "twitchsvc.net"},
	"discord.com":   {"discordapp.com", "discordapp.net", "discord.gg", "discord.media", "discordcdn.com"},
	"roblox.com":    {"rbxcdn.com", "roblox.cn", "robloxlabs.com"},
	"netflix.com":   {"nflxvideo.net", "nflximg.net", "nflxext.com", "nflxso.net"},
	"reddit.com":    {"redd.it", "redditmedia.com", "redditstatic.com", "preview.redd.it"},
}

// covers reports whether a list entry applies to domain d, one of the names
// on a host's parent chain: the entry itself, or a sibling of a main domain.
func covers(entry, d string) bool {
	e := Normalize(entry)
	if e == d {
		return true
	}
	for _, s := range siblings[e] {
		if s == d {
			return true
		}
	}
	return false
}
