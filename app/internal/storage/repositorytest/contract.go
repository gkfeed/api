package repositorytest

import (
	"errors"
	"sync"
	"testing"

	"gkfeed/api/internal/library"
)

type Fixture struct {
	Feeds       library.FeedRepository
	Items       library.ItemRepository
	InsertItems func(t *testing.T, feedID, count int) []int
}

type Factory func(t *testing.T) Fixture

// Run exercises behavior shared by every library storage adapter.
func Run(t *testing.T, factory Factory) {
	t.Helper()
	RunFeedCreation(t, factory)
	RunBatchFeedCreation(t, factory)
	RunFeedUpdate(t, factory)
	RunSharing(t, factory)
	t.Run("ownership ordering pagination and mutations", func(t *testing.T) {
		fixture := factory(t)
		feeds, items := fixture.Feeds, fixture.Items
		ctx := t.Context()
		ownerFeed, err := feeds.Add(ctx, 1, library.CreateFeedInput{Title: "owner", Type: "rss", URL: "https://one"})
		if err != nil || ownerFeed.ID == 0 || ownerFeed.UserID != 1 {
			t.Fatalf("Add() = %#v, %v", ownerFeed, err)
		}
		otherFeed, err := feeds.Add(ctx, 2, library.CreateFeedInput{Title: "other"})
		if err != nil {
			t.Fatal(err)
		}
		ownerFeeds, err := feeds.List(ctx, 1)
		if err != nil || len(ownerFeeds) != 1 || ownerFeeds[0].ID != ownerFeed.ID {
			t.Fatalf("List() = %#v, %v", ownerFeeds, err)
		}
		gotFeed, err := feeds.Get(ctx, 1, ownerFeed.ID)
		if err != nil || gotFeed != ownerFeed.Feed {
			t.Fatalf("Get feed = %#v, %v", gotFeed, err)
		}
		for _, test := range []struct{ userID, feedID int }{{2, ownerFeed.ID}, {1, 999999}} {
			if _, err := feeds.Get(ctx, test.userID, test.feedID); !errors.Is(err, library.ErrNotFound) {
				t.Fatalf("Get feed (%d, %d) error = %v", test.userID, test.feedID, err)
			}
		}
		empty, err := feeds.List(ctx, 99)
		if err != nil || empty == nil || len(empty) != 0 {
			t.Fatalf("empty List() = %#v, %v", empty, err)
		}

		ids := fixture.InsertItems(t, ownerFeed.ID, 3)
		otherIDs := fixture.InsertItems(t, otherFeed.ID, 1)
		details, err := items.Get(ctx, 1, ids[0])
		if err != nil || details.Item.ID != ids[0] || details.Feed.ID != ownerFeed.ID {
			t.Fatalf("Get() = %#v, %v", details, err)
		}
		for _, test := range []struct{ userID, itemID int }{{2, ids[0]}, {1, 999999}} {
			if _, err := items.Get(ctx, test.userID, test.itemID); !errors.Is(err, library.ErrNotFound) {
				t.Fatalf("Get(%d, %d) error = %v", test.userID, test.itemID, err)
			}
		}
		listed, err := items.List(ctx, 1)
		if err != nil || len(listed) != 3 || listed[0].ID != ids[2] || listed[2].ID != ids[0] {
			t.Fatalf("List items = %#v, %v", listed, err)
		}
		first, err := items.ListPage(ctx, 1, 0, nil, 2)
		if err != nil || len(first) != 2 {
			t.Fatalf("first page = %#v, %v", first, err)
		}
		cursor := first[1].ID
		second, err := items.ListPage(ctx, 1, 0, &cursor, 2)
		if err != nil || len(second) != 1 || second[0].ID != ids[0] {
			t.Fatalf("second page = %#v, %v", second, err)
		}
		summaries, err := items.ListSummaryPage(ctx, 1, 0, nil, 2)
		if err != nil || len(summaries) != len(first) {
			t.Fatalf("summary page = %#v, %v", summaries, err)
		}
		for i, item := range first {
			want := library.ItemSummary{ID: item.ID, FeedID: item.FeedID, Title: item.Title, Date: item.Date, Link: item.Link}
			if summaries[i] != want {
				t.Fatalf("summary = %#v, want %#v", summaries[i], want)
			}
		}
		summaryTail, err := items.ListSummaryPage(ctx, 1, 0, &cursor, 2)
		if err != nil || len(summaryTail) != 1 || summaryTail[0].ID != ids[0] {
			t.Fatalf("summary tail = %#v, %v", summaryTail, err)
		}
		emptySummaries, err := items.ListSummaryPage(ctx, 99, 0, nil, 2)
		if err != nil || emptySummaries == nil || len(emptySummaries) != 0 {
			t.Fatalf("empty summaries = %#v, %v", emptySummaries, err)
		}

		if err := items.Delete(ctx, 2, ids[0]); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("foreign Delete() error = %v", err)
		}
		if err := items.Delete(ctx, 1, ids[0]); err != nil {
			t.Fatalf("Delete() error = %v", err)
		}
		if err := items.Delete(ctx, 1, ids[0]); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("second Delete() error = %v", err)
		}
		if _, err := items.Get(ctx, 1, ids[0]); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("deleted item Get() error = %v", err)
		}

		if err := feeds.Delete(ctx, 1, otherFeed.ID); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("foreign feed Delete() error = %v", err)
		}
		if _, err := items.Get(ctx, 2, otherIDs[0]); err != nil {
			t.Fatalf("foreign feed changed: %v", err)
		}
		if err := feeds.Delete(ctx, 1, ownerFeed.ID); err != nil {
			t.Fatalf("feed Delete() error = %v", err)
		}
		for _, id := range ids[1:] {
			if _, err := items.Get(ctx, 1, id); !errors.Is(err, library.ErrNotFound) {
				t.Fatalf("cascade item %d error = %v", id, err)
			}
		}
	})
}

func RunBatchFeedCreation(t *testing.T, factory Factory) {
	t.Helper()
	t.Run("batch existing and new subscriptions", func(t *testing.T) {
		feeds := factory(t).Feeds
		posts := library.CreateFeedInput{Title: "Original", Type: "inst", URL: "https://www.instagram.com/example"}
		first, err := feeds.Add(t.Context(), 1, posts)
		if err != nil {
			t.Fatal(err)
		}
		posts.Title = "Replacement"
		stories := posts
		stories.Type = "stories"
		results, err := feeds.AddBatch(t.Context(), 1, []library.CreateFeedInput{stories, posts})
		if err != nil || len(results) != 2 {
			t.Fatalf("AddBatch = %#v, %v", results, err)
		}
		if !results[0].Created || results[0].Type != "stories" || results[1].Created || results[1].Feed != first.Feed {
			t.Fatalf("results = %#v", results)
		}
		repeat, err := feeds.AddBatch(t.Context(), 1, []library.CreateFeedInput{posts, stories})
		if err != nil || len(repeat) != 2 || repeat[0].Created || repeat[1].Created || repeat[0].ID != first.ID || repeat[1].ID != results[0].ID {
			t.Fatalf("repeat = %#v, %v", repeat, err)
		}
		other, err := feeds.AddBatch(t.Context(), 2, []library.CreateFeedInput{posts, stories})
		if err != nil || len(other) != 2 || !other[0].Created || !other[1].Created || other[0].ID == first.ID {
			t.Fatalf("other user = %#v, %v", other, err)
		}
	})
	t.Run("concurrent reversed batches", func(t *testing.T) {
		feeds := factory(t).Feeds
		const count = 12
		results := make([][]library.AddFeedResult, count)
		errs := make([]error, count)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range count {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				inputs := []library.CreateFeedInput{{Title: "Posts", Type: "inst", URL: "https://www.instagram.com/example"}, {Title: "Stories", Type: "stories", URL: "https://www.instagram.com/example"}}
				if i%2 == 1 {
					inputs[0], inputs[1] = inputs[1], inputs[0]
				}
				results[i], errs[i] = feeds.AddBatch(t.Context(), 1, inputs)
			}()
		}
		close(start)
		wg.Wait()
		created := map[library.FeedType]int{}
		ids := map[library.FeedType]int{}
		for i, batch := range results {
			if errs[i] != nil || len(batch) != 2 {
				t.Fatalf("batch %d = %#v, %v", i, batch, errs[i])
			}
			for j, result := range batch {
				wantType := library.FeedType("inst")
				if (i+j)%2 == 1 {
					wantType = "stories"
				}
				if result.Type != wantType {
					t.Fatalf("result order = %#v", batch)
				}
				if result.Created {
					created[result.Type]++
				}
				if id := ids[result.Type]; id != 0 && id != result.ID {
					t.Fatal("duplicate identity")
				}
				ids[result.Type] = result.ID
			}
		}
		if created["inst"] != 1 || created["stories"] != 1 {
			t.Fatalf("created = %#v", created)
		}
		listed, err := feeds.List(t.Context(), 1)
		if err != nil || len(listed) != 2 {
			t.Fatalf("listed = %#v, %v", listed, err)
		}
	})
}

func RunFeedUpdate(t *testing.T, factory Factory) {
	t.Helper()
	t.Run("update keeps identity and items", func(t *testing.T) {
		fixture := factory(t)
		feeds := fixture.Feeds
		feed, err := feeds.Add(t.Context(), 1, library.CreateFeedInput{Title: "old", Type: "inst", URL: "https://old"})
		if err != nil {
			t.Fatal(err)
		}
		itemID := fixture.InsertItems(t, feed.ID, 1)[0]
		want := feed.Feed
		want.Title, want.URL = "new", "https://new"
		updated, err := feeds.Update(t.Context(), 1, func(stored []library.Feed) ([]library.Feed, error) {
			if len(stored) != 1 || stored[0] != feed.Feed {
				t.Errorf("plan input = %#v", stored)
			}
			return []library.Feed{want}, nil
		})
		if err != nil || len(updated) != 1 || updated[0] != want {
			t.Fatalf("Update() = %#v, %v", updated, err)
		}
		details, err := fixture.Items.Get(t.Context(), 1, itemID)
		if err != nil || details.Feed != want {
			t.Fatalf("item after update = %#v, %v", details, err)
		}
		// A plan cannot reach another user's feed.
		if _, err := feeds.Update(t.Context(), 2, func([]library.Feed) ([]library.Feed, error) {
			return []library.Feed{{ID: feed.ID, URL: "https://stolen"}}, nil
		}); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("foreign Update() error = %v", err)
		}
		if got, err := feeds.Get(t.Context(), 1, feed.ID); err != nil || got != want {
			t.Fatalf("feed after foreign update = %#v, %v", got, err)
		}
	})
}

func RunFeedCreation(t *testing.T, factory Factory) {
	t.Helper()
	t.Run("feed identity", func(t *testing.T) {
		feeds := factory(t).Feeds
		input := library.CreateFeedInput{Title: "original", Type: "rss", URL: "https://same"}
		first, err := feeds.Add(t.Context(), 1, input)
		if err != nil || !first.Created {
			t.Fatalf("first = %#v, %v", first, err)
		}
		for _, title := range []string{"original", "changed"} {
			input.Title = title
			repeat, err := feeds.Add(t.Context(), 1, input)
			if err != nil || repeat.Created || repeat.Feed != first.Feed {
				t.Fatalf("repeat = %#v, %v", repeat, err)
			}
		}
		otherUser, err := feeds.Add(t.Context(), 2, input)
		if err != nil || !otherUser.Created || otherUser.ID == first.ID {
			t.Fatalf("other user = %#v, %v", otherUser, err)
		}
		input.Type = "web"
		otherType, err := feeds.Add(t.Context(), 1, input)
		if err != nil || !otherType.Created || otherType.ID == first.ID {
			t.Fatalf("other type = %#v, %v", otherType, err)
		}
	})
	t.Run("concurrent repeats", func(t *testing.T) {
		feeds := factory(t).Feeds
		const count = 12
		results := make([]library.AddFeedResult, count)
		errs := make([]error, count)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range count {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i], errs[i] = feeds.Add(t.Context(), 1, library.CreateFeedInput{Title: "same", Type: "rss", URL: "https://same"})
			}()
		}
		close(start)
		wg.Wait()
		created := 0
		for i, result := range results {
			if errs[i] != nil {
				t.Fatal(errs[i])
			}
			if result.Created {
				created++
			}
			if result.ID == 0 || result.Feed != results[0].Feed {
				t.Fatalf("result = %#v", result)
			}
		}
		if created != 1 {
			t.Fatalf("created = %d", created)
		}
		listed, err := feeds.List(t.Context(), 1)
		if err != nil || len(listed) != 1 {
			t.Fatalf("feeds = %#v, %v", listed, err)
		}
	})
}
