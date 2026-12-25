package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"gkfeed/api/internal/config"
)

type apiShare struct {
	apiDelivery
	RecipientUserID int `json:"recipient_user_id"`
	ItemID          int `json:"item_id"`
	FeedID          int `json:"feed_id"`
}

func TestInboxUsesRegularFeedRoutes(t *testing.T) {
	handler := newHandler(config.Config{SyncCursorSecret: "integration cursor key"}, resourceTestDatabase(t))
	call := func(method, path, username, body, key string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		if username != "" {
			request.SetBasicAuth(username, "secret")
		}
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	const shareBody = `{"item_id":22,"recipient_user_id":2,"note":"Read this"}`
	if response := call("POST", "/api/v1/shares", "owner", shareBody, "key"); response.Code != http.StatusNotFound {
		t.Fatalf("share before Inbox creation = %d %s", response.Code, response.Body.String())
	}

	// Both creation routes resolve to the same Inbox.
	created := decodeResponse[apiFeedMutation](t, call("POST", "/api/v1/add", "other", `{"title":"Inbox","type":"inbox","url":""}`, ""), 200)
	inbox := created.Item
	if !created.Created || inbox.Title != "Inbox" || inbox.Type != "inbox" || inbox.URL != "" || inbox.UserID != 2 {
		t.Fatalf("created Inbox = %#v", created)
	}
	for _, body := range []string{`{"type":"inbox"}`, `{"title":"Mine","type":"inbox","url":"https://ignored"}`} {
		repeated := decodeResponse[apiFeedMutation](t, call("POST", "/api/v1/add", "other", body, ""), 200)
		batch := decodeResponse[apiFeedCreation](t, call("POST", "/api/v2/feeds", "other", body, ""), 200)
		if repeated.Created || repeated.Item != inbox || len(batch.Results) != 1 || batch.Results[0].Created || batch.Results[0].Item != inbox {
			t.Fatalf("repeated creation with %s = %#v, %#v", body, repeated, batch)
		}
	}
	id := strconv.Itoa(inbox.ID)
	if response := call("DELETE", "/api/v1/delete?id="+id, "other", "", ""); response.Code != http.StatusConflict {
		t.Fatalf("v1 Inbox deletion = %d", response.Code)
	}
	assertResourceError(t, call("DELETE", "/api/v2/feeds/"+id, "other", "", ""), http.StatusConflict, "conflict", "Inbox feeds cannot be deleted")

	snapshot := decodeResponse[apiSyncPage](t, call("GET", "/api/v2/items/sync", "other", "", ""), 200)
	for _, test := range []struct {
		name, username, body, key string
		status                    int
	}{
		{"unauthenticated", "", shareBody, "key", 401},
		{"missing key", "owner", shareBody, "", 400},
		{"long key", "owner", shareBody, strings.Repeat("k", 201), 400},
		{"unknown field", "owner", `{"item_id":22,"recipient_user_id":2,"sender_user_id":2}`, "key", 400},
		{"missing recipient", "owner", `{"item_id":22}`, "key", 422},
		{"long note", "owner", `{"item_id":22,"recipient_user_id":2,"note":"` + strings.Repeat("я", 501) + `"}`, "key", 422},
		{"self share", "owner", `{"item_id":22,"recipient_user_id":1}`, "key", 403},
		{"foreign item", "other", `{"item_id":22,"recipient_user_id":1}`, "key", 404},
		{"unknown recipient", "owner", `{"item_id":22,"recipient_user_id":99}`, "key", 404},
	} {
		if response := call("POST", "/api/v1/shares", test.username, test.body, test.key); response.Code != test.status {
			t.Errorf("%s = %d %s, want %d", test.name, response.Code, response.Body.String(), test.status)
		}
	}

	share := decodeResponse[apiShare](t, call("POST", "/api/v1/shares", "owner", shareBody, "key"), 201)
	if share.ID == "" || share.SenderUserID != 1 || share.RecipientUserID != 2 || share.FeedID != inbox.ID || share.ItemID == 22 || share.Note == nil || *share.Note != "Read this" {
		t.Fatalf("share = %#v", share)
	}
	retry := decodeResponse[apiShare](t, call("POST", "/api/v1/shares", "owner", shareBody, "key"), 200)
	if retry.ID != share.ID || retry.ItemID != share.ItemID || retry.CreatedAt != share.CreatedAt {
		t.Fatalf("retry = %#v, want %#v", retry, share)
	}
	if response := call("POST", "/api/v1/shares", "owner", `{"item_id":23,"recipient_user_id":2}`, "key"); response.Code != http.StatusConflict {
		t.Fatalf("reused key = %d", response.Code)
	}

	// The copy arrives through every item route the clients read.
	changes := decodeResponse[apiChangesPage](t, call("GET", "/api/v2/items/changes?cursor="+url.QueryEscape(snapshot.SyncCursor), "other", "", ""), 200)
	received := map[string][]apiItem{
		"changes": changes.Upserted,
		"sync":    decodeResponse[apiSyncPage](t, call("GET", "/api/v2/items/sync", "other", "", ""), 200).Items,
	}
	for _, path := range []string{"/api/v1/get_items", "/api/v2/items"} {
		for _, view := range []string{"full", "summary"} {
			query := path + "?view=" + view + "&feed_id="
			received[path+" "+view] = decodeResponse[apiItemPage](t, call("GET", query+id, "other", "", ""), 200).Items
			if other := decodeResponse[apiItemPage](t, call("GET", query+"11", "other", "", ""), 200); len(other.Items) != 0 {
				t.Errorf("%s returned items of a foreign feed: %#v", path, other)
			}
		}
		if response := call("GET", path+"?feed_id=0", "other", "", ""); response.Code != http.StatusBadRequest {
			t.Errorf("%s feed_id=0 = %d", path, response.Code)
		}
	}
	for route, items := range received {
		if len(items) != 1 || items[0].ID != share.ItemID || items[0].FeedID != inbox.ID || items[0].Title != "Item" ||
			items[0].Delivery == nil || items[0].Delivery.ID != share.ID || items[0].Delivery.SenderUserID != 1 ||
			items[0].Delivery.Note == nil || *items[0].Delivery.Note != "Read this" || items[0].Delivery.CreatedAt != share.CreatedAt {
			t.Errorf("%s = %#v", route, items)
		}
	}
	if response := call("GET", "/api/v2/items/22", "owner", "", ""); strings.Contains(response.Body.String(), "delivery") {
		t.Errorf("source item exposes delivery data: %s", response.Body.String())
	}

	if response := call("DELETE", "/api/v1/items/"+strconv.Itoa(share.ItemID), "other", "", ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete received item = %d", response.Code)
	}
	if page := decodeResponse[apiItemPage](t, call("GET", "/api/v1/get_items?feed_id="+id, "other", "", ""), 200); len(page.Items) != 0 {
		t.Fatalf("Inbox after deletion = %#v", page)
	}
}
