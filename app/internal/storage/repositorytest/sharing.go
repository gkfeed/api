package repositorytest

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"gkfeed/api/internal/library"
)

func RunSharing(t *testing.T, factory Factory) {
	t.Helper()
	// User 1 owns a source item. User 2 has an Inbox.
	setup := func(t *testing.T) (Fixture, library.Feed, library.ShareInput) {
		t.Helper()
		fixture := factory(t)
		source, err := fixture.Feeds.Add(t.Context(), 1, library.CreateFeedInput{Title: "source", Type: "rss", URL: "https://source"})
		if err != nil {
			t.Fatal(err)
		}
		inbox, err := fixture.Feeds.Add(t.Context(), 2, library.InboxFeed())
		if err != nil {
			t.Fatal(err)
		}
		note := "Worth reading"
		return fixture, inbox.Feed, library.ShareInput{
			ItemID: fixture.InsertItems(t, source.ID, 1)[0], RecipientUserID: 2, Note: &note, IdempotencyKey: "key",
		}
	}

	t.Run("share delivery and retries", func(t *testing.T) {
		fixture, inbox, input := setup(t)
		items, ctx := fixture.Items, t.Context()
		source, err := items.Get(ctx, 1, input.ItemID)
		if err != nil {
			t.Fatal(err)
		}

		// Neither a foreign item nor a recipient without an Inbox can be used.
		if _, err := items.Share(ctx, 2, input); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("foreign item error = %v", err)
		}
		noInbox := input
		noInbox.RecipientUserID = 1
		if _, err := items.Share(ctx, 1, noInbox); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("missing Inbox error = %v", err)
		}

		share, err := items.Share(ctx, 1, input)
		if err != nil || !share.Created || share.ID == "" || share.ItemID == input.ItemID || share.FeedID != inbox.ID {
			t.Fatalf("Share() = %#v, %v", share, err)
		}
		wantRetry := share
		wantRetry.Created = false
		if retry, err := items.Share(ctx, 1, input); err != nil || !reflect.DeepEqual(retry, wantRetry) {
			t.Fatalf("retry = %#v, %v, want %#v", retry, err, wantRetry)
		}
		changed := input
		changed.Note = nil
		if _, err := items.Share(ctx, 1, changed); !errors.Is(err, library.ErrIdempotencyConflict) {
			t.Fatalf("reused key error = %v", err)
		}

		// The copy outlives its source and carries delivery data in every view.
		if err := items.Delete(ctx, 1, input.ItemID); err != nil {
			t.Fatal(err)
		}
		details, err := items.Get(ctx, 2, share.ItemID)
		if err != nil || details.Feed != inbox || details.Item.Title != source.Item.Title || !details.Item.Date.Equal(source.Item.Date) {
			t.Fatalf("copy = %#v, %v", details, err)
		}
		page, err := items.ListPage(ctx, 2, inbox.ID, nil, 10)
		if err != nil || len(page) != 1 {
			t.Fatalf("Inbox page = %#v, %v", page, err)
		}
		summaries, err := items.ListSummaryPage(ctx, 2, inbox.ID, nil, 10)
		if err != nil || len(summaries) != 1 {
			t.Fatalf("Inbox summaries = %#v, %v", summaries, err)
		}
		snapshot, err := items.SyncPage(ctx, 2, 0, 0, 0, 10)
		if err != nil || len(snapshot.Items) != 1 {
			t.Fatalf("sync page = %#v, %v", snapshot, err)
		}
		changes, err := items.Changes(ctx, 2, 0, 10)
		if err != nil || len(changes.Changes) != 1 || changes.Changes[0].Item == nil {
			t.Fatalf("changes = %#v, %v", changes, err)
		}
		for view, delivery := range map[string]*library.Delivery{
			"item": details.Item.Delivery, "page": page[0].Delivery, "summary": summaries[0].Delivery,
			"sync": snapshot.Items[0].Delivery, "changes": changes.Changes[0].Item.Delivery,
		} {
			if !reflect.DeepEqual(delivery, &share.Delivery) {
				t.Errorf("%s delivery = %#v, want %#v", view, delivery, share.Delivery)
			}
		}

		// Deleting the copy must not let a late retry deliver it again.
		if err := items.Delete(ctx, 2, share.ItemID); err != nil {
			t.Fatal(err)
		}
		if retry, err := items.Share(ctx, 1, input); err != nil || !reflect.DeepEqual(retry, wantRetry) {
			t.Fatalf("retry after deletion = %#v, %v", retry, err)
		}
		if left, err := items.List(ctx, 2); err != nil || len(left) != 0 {
			t.Fatalf("items after deletion = %#v, %v", left, err)
		}
	})

	t.Run("concurrent share retries", func(t *testing.T) {
		fixture, _, input := setup(t)
		const count = 12
		shares := make([]library.ShareResult, count)
		errs := make([]error, count)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range count {
			wg.Go(func() {
				<-start
				shares[i], errs[i] = fixture.Items.Share(t.Context(), 1, input)
			})
		}
		close(start)
		wg.Wait()
		created := 0
		for i, share := range shares {
			if errs[i] != nil || share.ID != shares[0].ID {
				t.Fatalf("share %d = %#v, %v", i, share, errs[i])
			}
			if share.Created {
				created++
			}
		}
		if items, err := fixture.Items.List(t.Context(), 2); created != 1 || err != nil || len(items) != 1 {
			t.Fatalf("created = %d, items = %#v, %v", created, items, err)
		}
	})

	t.Run("Inbox feed is permanent", func(t *testing.T) {
		fixture, inbox, _ := setup(t)
		if err := fixture.Feeds.Delete(t.Context(), 2, inbox.ID); !errors.Is(err, library.ErrInboxDeletion) {
			t.Fatalf("Delete(Inbox) error = %v", err)
		}
		if err := fixture.Feeds.Delete(t.Context(), 1, inbox.ID); !errors.Is(err, library.ErrNotFound) {
			t.Fatalf("foreign Delete(Inbox) error = %v", err)
		}
	})
}
