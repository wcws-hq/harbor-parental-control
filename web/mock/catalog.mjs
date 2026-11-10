// Content catalogs used to fabricate believable activity per child.

const site = (host, path, title) => ({ host, path, title });

export const CATALOG = {
  imran: {
    browser: { windows: 'chrome.exe', darwin: 'Google Chrome' },
    sites: [
      site('www.youtube.com', '/watch?v=hT3x9Kq2LmA', 'Build an automatic wheat farm in Minecraft 1.21 - YouTube'),
      site('www.youtube.com', '/watch?v=Vb82pQzR0dE', 'Redstone computer: a working calculator - YouTube'),
      site('www.youtube.com', '/watch?v=nL5cWw1xYtU', 'Premier League highlights: matchweek 11 - YouTube'),
      site('www.khanacademy.org', '/math/algebra/x2f8bb11595b61c86:linear-equations-graphs', 'Linear equations & graphs | Algebra | Khan Academy'),
      site('www.khanacademy.org', '/computing/computer-programming/programming', 'Intro to JS: Drawing & Animation | Khan Academy'),
      site('docs.google.com', '/document/d/1xT9aPqLw0sBnVf2/edit', 'Science fair project draft - Google Docs'),
      site('docs.google.com', '/presentation/d/1mQ7ZrKc4HvTe8/edit', 'Volcanoes and tectonic plates - Google Slides'),
      site('en.wikipedia.org', '/wiki/Volcano', 'Volcano - Wikipedia'),
      site('en.wikipedia.org', '/wiki/Photosynthesis', 'Photosynthesis - Wikipedia'),
      site('www.minecraft.net', '/en-us/article/tricky-trials', 'Minecraft 1.21: Tricky Trials | Minecraft'),
      site('minecraft.wiki', '/w/Redstone_circuits', 'Redstone circuits - Minecraft Wiki'),
      site('classroom.google.com', '/c/NjI4MDQ1OTE0Mjk3', 'Year 8 Science - Google Classroom'),
      site('www.bbc.co.uk', '/sport/football', 'Football - BBC Sport'),
      site('store.steampowered.com', '/app/105600/Terraria/', 'Terraria on Steam'),
      site('www.bbc.co.uk', '/bitesize/subjects/zrkw2hv', 'KS3 Maths - BBC Bitesize'),
    ],
    apps: [
      { app: 'javaw.exe', title: 'Minecraft 1.21.4 - Singleplayer' },
      { app: 'WINWORD.EXE', title: 'Science fair project.docx - Word' },
      { app: 'Spotify.exe', title: 'Spotify Free' },
      { app: 'Terraria.exe', title: 'Terraria: Journey Begins' },
    ],
    searches: [
      ['Google', 'how to make an automatic wheat farm minecraft'],
      ['Google', 'photosynthesis diagram year 8'],
      ['YouTube', 'minecraft shaders 1.21 install'],
      ['Bing', 'premier league table'],
      ['Google', 'how do volcanoes erupt for kids'],
      ['Google', 'linear equations worksheet pdf'],
      ['YouTube', 'redstone tutorial pistons'],
      ['Google', 'best laptop for coding under 500'],
      ['Google', 'terraria calamity mod guide'],
    ],
    flagged: [
      { engine: 'Google', query: 'is vaping really that bad', term: 'vape', pack: 'Drugs and vaping' },
      { engine: 'Google', query: 'how to stop bullying in a group chat', term: 'bullying' },
    ],
    blocks: [
      { host: 'www.reddit.com', path: '/r/Minecraft/', reason: 'ask-list', detail: '', askable: true },
      { host: 'www.twitch.tv', path: '/directory/game/Minecraft', reason: 'ask-list', detail: '', askable: true },
      { host: 'discord.com', path: '/channels/@me', reason: 'category', detail: 'chat', askable: false, dns: true },
      { host: 'www.instagram.com', path: '/', reason: 'category', detail: 'social', askable: true },
      { host: 'www.tiktok.com', path: '/foryou', reason: 'blacklist', detail: '', askable: false },
      { host: 'www.bet365.com', path: '/', reason: 'category', detail: 'gambling', askable: false },
      { host: 'proxysite.com', path: '/', reason: 'category', detail: 'proxy-vpn', askable: false },
      { host: 'freeadultcams.net', path: '/', reason: 'category', detail: 'adult', askable: false },
      { host: 'www.google.com', path: '/search?q=nsfw+minecraft+skins', reason: 'keyword', detail: 'Sexual content', askable: false },
    ],
  },

  zaynab: {
    browser: { windows: 'chrome.exe', darwin: 'Safari' },
    sites: [
      site('www.khanacademy.org', '/math/cc-sixth-grade-math/cc-6th-fractions-decimals', 'Fractions and decimals | Khan Academy'),
      site('en.wikipedia.org', '/wiki/Octopus', 'Octopus - Wikipedia'),
      site('en.wikipedia.org', '/wiki/Great_Barrier_Reef', 'Great Barrier Reef - Wikipedia'),
      site('docs.google.com', '/document/d/1bK4nSvEw7ZaPq/edit', "Book report: Charlotte's Web - Google Docs"),
      site('www.bbc.co.uk', '/bitesize/primary', 'Primary - BBC Bitesize'),
      site('www.bbc.co.uk', '/bitesize/articles/zjf2r2p', 'Equivalent fractions - Year 6 Maths - BBC Bitesize'),
      site('www.duolingo.com', '/learn', 'Duolingo - Learn Arabic'),
      site('classroom.google.com', '/c/NjI4MDQ1OTE0Mzg4', 'Year 6 - Google Classroom'),
      site('www.nationalgeographic.com', '/animals/', 'Animals | National Geographic'),
      site('www.canva.com', '/design/DAF9xQ2mLk/edit', 'Ocean animals poster - Canva'),
    ],
    apps: [
      { app: 'Pages', title: 'Book report.pages' },
      { app: 'Keynote', title: 'Ocean animals.key' },
      { app: 'Notes', title: 'Spelling words' },
      { app: 'Music', title: 'Music' },
      { app: 'Preview', title: 'reef-photo.jpg' },
    ],
    searches: [
      ['Google', 'how do octopus change colour'],
      ['Google', 'bbc bitesize fractions year 6'],
      ['Google', 'cute capybara pictures'],
      ['Bing', 'ocean animals facts for kids'],
      ['Google', 'how many arms does an octopus have'],
      ['DuckDuckGo', 'charlottes web chapter summary'],
      ['Google', 'easy origami fox'],
      ['Google', 'arabic alphabet song'],
    ],
    flagged: [{ engine: 'Google', query: 'how to deal with bullying at school', term: 'bullying' }],
    blocks: [
      { host: 'www.youtube.com', path: '/results?search_query=slime+asmr', reason: 'category', detail: 'video', askable: true },
      { host: 'www.youtube.com', path: '/', reason: 'category', detail: 'video', askable: true },
      { host: 'www.tiktok.com', path: '/', reason: 'blacklist', detail: '', askable: false },
      { host: 'scratch.mit.edu', path: '/', reason: 'not-approved', detail: '', askable: true },
      { host: 'www.coolmathgames.com', path: '/', reason: 'category', detail: 'games', askable: true },
      { host: 'www.pinterest.com', path: '/search/pins/?q=origami', reason: 'not-approved', detail: '', askable: true },
      { host: 'www.snapchat.com', path: '/', reason: 'category', detail: 'social', askable: false },
    ],
  },

  idris: {
    browser: { windows: 'chrome.exe', darwin: 'Safari' },
    sites: [
      site('pbskids.org', '/games/', 'Games | PBS KIDS'),
      site('pbskids.org', '/wildkratts/', 'Wild Kratts | PBS KIDS'),
      site('www.abcya.com', '/games/counting_to_100', 'Counting to 100 - ABCya'),
      site('www.abcya.com', '/', 'ABCya! Educational Computer Games and Apps for Kids'),
      site('www.khanacademy.org', '/math/early-math', 'Early math | Khan Academy'),
      site('kids.nationalgeographic.com', '/animals/', 'Animals | National Geographic Kids'),
      site('www.starfall.com', '/h/', 'Starfall: Learn to Read'),
    ],
    apps: [
      { app: 'mspaint.exe', title: 'Untitled - Paint' },
      { app: 'mspaint.exe', title: 'dinosaur.png - Paint' },
      { app: 'TuxPaint.exe', title: 'Tux Paint' },
    ],
    searches: [
      ['Google', 'pictures of tigers'],
      ['Google', 'how big is a blue whale'],
      ['Google', 'dinosaur colouring pages'],
      ['Google', 'wild kratts games'],
    ],
    flagged: [],
    blocks: [
      { host: 'www.youtube.com', path: '/', reason: 'category', detail: 'video', askable: true },
      { host: 'www.roblox.com', path: '/games', reason: 'not-approved', detail: '', askable: true },
      { host: 'www.minecraft.net', path: '/', reason: 'not-approved', detail: '', askable: false, dns: true },
      { host: 'www.coolmathgames.com', path: '/', reason: 'category', detail: 'games', askable: true },
    ],
  },

  sam: {
    browser: { windows: 'chrome.exe', darwin: 'Safari' },
    sites: [
      site('www.youtube.com', '/watch?v=Ck3sP0tY8wM', 'Easy guitar chords for beginners - YouTube'),
      site('www.reddit.com', '/r/guitars/', 'r/guitars'),
      site('en.wikipedia.org', '/wiki/Fingerstyle_guitar', 'Fingerstyle guitar - Wikipedia'),
      site('www.ultimate-guitar.com', '/explore', 'Explore tabs - Ultimate Guitar'),
    ],
    apps: [{ app: 'Spotify.exe', title: 'Spotify Free' }],
    searches: [['Google', 'beginner fingerstyle songs']],
    flagged: [],
    blocks: [],
  },
};

export const SEARCH_URL = {
  Google: (q) => `https://www.google.com/search?q=${encodeURIComponent(q).replace(/%20/g, '+')}`,
  Bing: (q) => `https://www.bing.com/search?q=${encodeURIComponent(q).replace(/%20/g, '+')}`,
  YouTube: (q) => `https://www.youtube.com/results?search_query=${encodeURIComponent(q).replace(/%20/g, '+')}`,
  DuckDuckGo: (q) => `https://duckduckgo.com/?q=${encodeURIComponent(q).replace(/%20/g, '+')}`,
};

/** The request that appears 20 s after the first SSE client connects. */
export const NEW_REQUEST = {
  host: 'scratch.mit.edu',
  url: 'https://scratch.mit.edu/projects/editor/',
  title: 'Scratch - Imagine, Program, Share',
  note: 'Can I use this to make a game for my class project? Miss Okafor said we could.',
};

export const CATEGORY_META = [
  { name: 'adult', label: 'Adult content', description: 'Pornography and sexually explicit sites.', count: 1840 },
  { name: 'gambling', label: 'Gambling', description: 'Betting, casinos, lotteries and poker sites.', count: 912 },
  { name: 'drugs', label: 'Drugs', description: 'Sites selling or promoting illegal drugs and vaping products.', count: 466 },
  { name: 'malware', label: 'Malware and phishing', description: 'Known malicious, scam and phishing domains.', count: 2310 },
  { name: 'proxy-vpn', label: 'Proxies and VPNs', description: 'Tools that help bypass filtering.', count: 584 },
  { name: 'social', label: 'Social media', description: 'Social networks and photo or video feeds.', count: 138 },
  { name: 'games', label: 'Games', description: 'Browser games and game stores.', count: 305 },
  { name: 'video', label: 'Video', description: 'Video sharing and streaming sites.', count: 97 },
  { name: 'chat', label: 'Chat and messaging', description: 'Messengers, group chat and random chat sites.', count: 121 },
];

export const CATEGORY_PRESETS = [
  { category: 'adult', label: 'Full adult list', description: 'About 150,000 adult domains from the Block List Project.', url: 'https://blocklistproject.github.io/Lists/porn.txt' },
  { category: 'gambling', label: 'Full gambling list', description: 'Casinos, sportsbooks and betting affiliates.', url: 'https://blocklistproject.github.io/Lists/gambling.txt' },
  { category: 'drugs', label: 'Full drugs list', description: 'Drug marketplaces and related sites.', url: 'https://blocklistproject.github.io/Lists/drugs.txt' },
  { category: 'malware', label: 'Full malware list', description: 'Domains hosting malware, ransomware and exploit kits.', url: 'https://blocklistproject.github.io/Lists/malware.txt' },
  { category: 'social', label: 'Facebook and Instagram', description: 'Meta social network domains.', url: 'https://blocklistproject.github.io/Lists/facebook.txt' },
  { category: 'social', label: 'TikTok', description: 'TikTok domains.', url: 'https://blocklistproject.github.io/Lists/tiktok.txt' },
];
