package services

import (
	"errors"
	"fmt"
	"strings"

	"gkfeed/api/internal/library"
)

var ErrInvalidRename = errors.New("invalid feed rename request")

// RenameInstagramProfile plans moving a feed, and every other feed of the same
// Instagram profile, to the profile in rawURL. The plan returns those feeds in
// their original order, unchanged if they already use the requested profile.
func RenameInstagramProfile(feedID int, rawURL string) (library.FeedPlan, error) {
	u, err := parseFeedURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: url must be an absolute HTTP(S) URL without credentials", ErrInvalidRename)
	}
	name := instagramUsername(u)
	if name == "" {
		return nil, fmt.Errorf("%w: url must be an Instagram profile", ErrInvalidRename)
	}
	return func(feeds []library.Feed) ([]library.Feed, error) {
		oldName, found := "", false
		for _, feed := range feeds {
			if feed.ID == feedID {
				oldName, found = storedInstagramUsername(feed.URL), true
				break
			}
		}
		if !found {
			return nil, library.ErrNotFound
		}
		if oldName == "" {
			return nil, fmt.Errorf("%w: the feed is not an Instagram profile", ErrInvalidRename)
		}
		var renamed []library.Feed
		count := map[library.FeedType]int{}
		for _, feed := range feeds {
			if strings.EqualFold(storedInstagramUsername(feed.URL), oldName) {
				renamed = append(renamed, feed)
				count[feed.Type]++
			}
		}
		if strings.EqualFold(oldName, name) {
			return renamed, nil
		}
		// Old records may spell a profile URL differently, so the unique
		// constraint alone does not catch every duplicate.
		for _, feed := range feeds {
			if strings.EqualFold(storedInstagramUsername(feed.URL), name) {
				count[feed.Type]++
			}
		}
		for _, feed := range renamed {
			if count[feed.Type] > 1 {
				return nil, library.ErrFeedExists
			}
		}
		for i := range renamed {
			if strings.EqualFold(strings.TrimSpace(renamed[i].Title), oldName) {
				renamed[i].Title = name
			}
			renamed[i].URL = instagramProfileURL(name)
		}
		return renamed, nil
	}, nil
}

func storedInstagramUsername(rawURL string) string {
	u, err := parseFeedURL(rawURL)
	if err != nil {
		return ""
	}
	return instagramUsername(u)
}
