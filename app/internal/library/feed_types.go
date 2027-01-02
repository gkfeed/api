package library

// The API catalog is shared by explicit validation, Jev criteria and discovery.
// Changes to parser capabilities must be reflected here deliberately.
type FeedTypeOption struct {
	Type        FeedType
	Description string
}

var feedTypeOptions = []FeedTypeOption{
	{Type: "web", Description: "A general website, RSS or Atom feed that does not match a more specific type."},
	{Type: "github", Description: "Releases from a public GitHub repository."},
	{Type: "telegram", Description: "Posts from a public Telegram channel."},
	{Type: "tiktok", Description: "A TikTok creator or feed."},
	{Type: "kinogo", Description: "A Kinogo movie or TV source."},
	{Type: "twitch", Description: "A Twitch channel."},
	{Type: "kick", Description: "Live streams from a Kick channel."},
	{Type: "yummyanime", Description: "A YummyAnime source."},
	{Type: "shiki", Description: "A Shikimori anime or manga source."},
	{Type: "reddit", Description: "A Reddit community or user feed."},
	{Type: "vk", Description: "A VK community or profile feed."},
	{Type: "vkvideo", Description: "Videos from a VK Video channel on vkvideo.ru."},
	{Type: "rutube", Description: "Videos from a RUTUBE channel."},
	{Type: "dzen", Description: "Videos and shorts from a Dzen channel."},
	{Type: "yt", Description: "A YouTube channel, playlist or search results feed."},
	{Type: "ranobe.me", Description: "A Ranobe.me light novel source."},
	{Type: "spoti", Description: "A Spotify artist feed."},
	{Type: "rezka", Description: "A Rezka movie or TV source."},
	{Type: "inst", Description: "An Instagram profile or posts feed."},
	{Type: "stories", Description: "An Instagram stories feed."},
	{Type: "insolarance", Description: "An Insolarance source."},
	{Type: "mangalib", Description: "A MangaLib title or feed."},
	{Type: "x", Description: "An X or Twitter profile feed."},
	{Type: "spoti:playlist", Description: "A Spotify playlist."},
	{Type: "onefootball", Description: "A OneFootball team, competition or match source."},
	{Type: "rtl", Description: "An RTL source."},
	{Type: "rezka:collection", Description: "A Rezka collection rather than one movie or TV title."},
	{Type: "matreshka", Description: "A Matreshka video source."},
	{Type: "shiki:ongoing", Description: "A Shikimori ongoing releases feed."},
	{Type: "anilibria", Description: "An AniLibria anime source."},
	{Type: "pornhub", Description: "A PornHub creator or video feed."},
	{Type: "hltv", Description: "An HLTV team, event, news or match source."},
	{Type: "liquidpedia", Description: "A Liquipedia esports source."},
	{Type: "liveball", Description: "The featured match on the Liveball homepage."},
	{Type: "sasflix", Description: "A Sasflix movie or TV source."},
	{Type: "porno365", Description: "A Porno365 source."},
	{Type: "author.today", Description: "New chapters of a book on Author.Today."},
	{Type: "soundcloud", Description: "Tracks from a SoundCloud profile."},
	{Type: "epic:freegames", Description: "Free game promotions on the Epic Games Store."},
	{Type: "steam:wishlist", Description: "Discounts on games in a public or shared Steam wishlist."},
	{Type: "steam:popular-new", Description: "Popular New Releases on the Steam Store homepage."},
	{Type: "gog:free", Description: "Limited-time giveaways on GOG."},
	{Type: "boosty", Description: "Video posts from a Boosty creator."},
}

// InboxFeedType marks the feed that receives items shared by other users. It has
// no parser, so it stays out of the catalog above and is never auto-detected.
const InboxFeedType FeedType = "inbox"

// InboxFeed is the input for every Inbox. Its fixed URL makes the regular
// (user, URL, type) feed identity allow one Inbox per user.
func InboxFeed() CreateFeedInput {
	return CreateFeedInput{Title: "Inbox", Type: InboxFeedType}
}

func FeedTypeOptions() []FeedTypeOption {
	return append([]FeedTypeOption(nil), feedTypeOptions...)
}

func IsFeedType(value FeedType) bool {
	for _, option := range feedTypeOptions {
		if option.Type == value {
			return true
		}
	}
	return false
}
