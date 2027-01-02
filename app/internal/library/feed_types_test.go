package library

import "testing"

func TestIsFeedType(t *testing.T) {
	for _, typ := range []FeedType{
		"github", "telegram", "vkvideo", "rutube", "dzen", "liveball", "author.today",
		"soundcloud", "epic:freegames", "steam:wishlist", "steam:popular-new", "gog:free", "boosty", "yt", "kick",
	} {
		if !IsFeedType(typ) {
			t.Errorf("expected feed type %q to be supported", typ)
		}
	}
}
