package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"gkfeed/api/internal/config"
)

const insertFeed = "INSERT INTO feed (id, title, url, type, user_id) VALUES (?, ?, ?, ?, ?)"

func TestFeedRenameMovesEveryProfileFeed(t *testing.T) {
	database := resourceTestDatabase(t)
	handler := newHandler(config.Config{}, database)
	for _, row := range [][]any{
		{31, "Old.Name", "https://instagram.com/Old.Name/", "inst", 1},
		{32, "My stories", "https://www.instagram.com/old.name", "stories", 1},
		{33, "old.name2", "https://www.instagram.com/old.name2", "inst", 1},
		{34, "old.name", "https://www.instagram.com/old.name", "inst", 2},
	} {
		execFixture(t, database, insertFeed, row...)
	}
	execFixture(t, database, "INSERT INTO item (id, feed_id, title, text, date, link) VALUES (40, 31, 'Post', '', '2026-01-01T00:00:00Z', 'https://www.instagram.com/p/1')")
	unrelated := func() []apiFeed {
		t.Helper()
		var kept []apiFeed
		for _, user := range []string{"owner", "other"} {
			for _, feed := range decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", user), 200) {
				if feed.ID != 31 && feed.ID != 32 {
					kept = append(kept, feed)
				}
			}
		}
		return kept
	}
	before := unrelated()

	body := `{"url":"https://Instagram.com/New_Name/?x=1#feed-renamed"}`
	want := []apiFeed{
		{ID: 32, UserID: 1, Title: "My stories", Type: "stories", URL: "https://www.instagram.com/new_name"},
		{ID: 31, UserID: 1, Title: "New_Name", Type: "inst", URL: "https://www.instagram.com/new_name"},
	}
	// The repeat uses the other feed of the pair and must change nothing.
	for _, path := range []string{"/api/v2/feeds/31", "/api/v2/feeds/31", "/api/v2/feeds/32"} {
		got := decodeResponse[[]apiFeed](t, resourceRequest(handler, "PATCH", path, "owner", body), 200)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("PATCH %s = %#v, want %#v", path, got, want)
		}
	}
	if after := unrelated(); !reflect.DeepEqual(before, after) {
		t.Fatalf("unrelated feeds changed: before %#v, after %#v", before, after)
	}
	details := decodeResponse[struct {
		Feed apiFeed `json:"feed"`
		Item apiItem `json:"item"`
	}](t, resourceRequest(handler, "GET", "/api/v2/items/40", "owner"), 200)
	if details.Feed != want[1] || details.Item.FeedID != 31 {
		t.Fatalf("item after rename = %#v", details)
	}
}

func TestFeedRenameConflictChangesNothing(t *testing.T) {
	for _, test := range []struct {
		name string
		rows [][]any
	}{
		{"canonical URL", [][]any{{33, "New", "https://www.instagram.com/new", "stories", 1}}},
		{"differently spelled URL", [][]any{{33, "New", "http://instagram.com/New/", "stories", 1}}},
		{"duplicate old profile", [][]any{{33, "Old", "https://instagram.com/OLD/", "inst", 1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			database := resourceTestDatabase(t)
			handler := newHandler(config.Config{}, database)
			for _, row := range append(test.rows,
				[]any{31, "old", "https://www.instagram.com/old", "inst", 1},
				[]any{32, "old", "https://www.instagram.com/old", "stories", 1}) {
				execFixture(t, database, insertFeed, row...)
			}
			before := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
			response := resourceRequest(handler, "PATCH", "/api/v2/feeds/31", "owner", `{"url":"https://www.instagram.com/new"}`)
			assertResourceError(t, response, 409, "conflict", "A feed of the same type already uses this profile")
			after := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
			if !reflect.DeepEqual(before, after) {
				t.Fatalf("conflict changed feeds: before %#v, after %#v", before, after)
			}
		})
	}
}

func TestFeedRenameIgnoresFeedsThatDoNotCollide(t *testing.T) {
	database := resourceTestDatabase(t)
	handler := newHandler(config.Config{}, database)
	for _, row := range [][]any{
		{31, "old", "https://www.instagram.com/old", "inst", 1},
		{32, "new", "https://www.instagram.com/new", "stories", 1},
		{33, "new", "https://instagram.com/New", "stories", 1},
		{34, "new", "https://www.instagram.com/new", "inst", 2},
	} {
		execFixture(t, database, insertFeed, row...)
	}
	got := decodeResponse[[]apiFeed](t, resourceRequest(handler, "PATCH", "/api/v2/feeds/31", "owner", `{"url":"https://www.instagram.com/new"}`), 200)
	want := []apiFeed{{ID: 31, UserID: 1, Title: "new", Type: "inst", URL: "https://www.instagram.com/new"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("rename = %#v, want %#v", got, want)
	}
}

func TestFeedRenameRollsBackOnFailure(t *testing.T) {
	database := resourceTestDatabase(t)
	handler := newHandler(config.Config{}, database)
	execFixture(t, database, insertFeed, 31, "old", "https://www.instagram.com/old", "inst", 1)
	execFixture(t, database, insertFeed, 32, "old", "https://www.instagram.com/old", "stories", 1)
	// Feed 32 is written first, so its update must be undone.
	execFixture(t, database, `CREATE TRIGGER reject_rename BEFORE UPDATE ON feed WHEN NEW.id = 31 BEGIN SELECT RAISE(ABORT,'private failure'); END`)
	before := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
	response := resourceRequest(handler, "PATCH", "/api/v2/feeds/31", "owner", `{"url":"https://www.instagram.com/new"}`)
	assertResourceError(t, response, 500, "internal_error", "Internal Server Error")
	after := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("failed rename changed feeds: before %#v, after %#v", before, after)
	}
}

func TestFeedRenameRejectsInvalidRequests(t *testing.T) {
	database := resourceTestDatabase(t)
	handler := newHandler(config.Config{}, database)
	execFixture(t, database, insertFeed, 31, "old", "https://www.instagram.com/old", "inst", 1)
	execFixture(t, database, insertFeed, 32, "Inbox", "", "inbox", 1)
	before := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
	for _, test := range []struct{ name, path, body string }{
		{"feed is not Instagram", "/api/v2/feeds/11", `{"url":"https://www.instagram.com/new"}`},
		{"feed is Inbox", "/api/v2/feeds/32", `{"url":"https://www.instagram.com/new"}`},
		{"URL is another site", "/api/v2/feeds/31", `{"url":"https://example.com/new"}`},
		{"URL is a post", "/api/v2/feeds/31", `{"url":"https://www.instagram.com/p/abc"}`},
		{"URL is a reserved path", "/api/v2/feeds/31", `{"url":"https://www.instagram.com/explore"}`},
		{"URL is relative", "/api/v2/feeds/31", `{"url":"new"}`},
		{"missing URL", "/api/v2/feeds/31", `{}`},
		{"unknown field", "/api/v2/feeds/31", `{"url":"https://www.instagram.com/new","title":"x"}`},
		{"malformed JSON", "/api/v2/feeds/31", `{`},
		{"empty body", "/api/v2/feeds/31", ``},
	} {
		t.Run(test.name, func(t *testing.T) {
			body := decodeResponse[map[string]string](t, resourceRequest(handler, "PATCH", test.path, "owner", test.body), 400)
			if len(body) != 2 || body["error"] != "invalid_rename" || body["message"] == "" {
				t.Fatalf("error = %#v", body)
			}
		})
	}
	after := decodeResponse[[]apiFeed](t, resourceRequest(handler, "GET", "/api/v2/feeds", "owner"), 200)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("rejected requests changed feeds: before %#v, after %#v", before, after)
	}
}

func TestFeedRenameFromBrowser(t *testing.T) {
	database, cfg := browserFixture(t)
	handler := newHandler(cfg, database)
	execFixture(t, database, insertFeed, 31, "old", "https://www.instagram.com/old", "inst", 1)
	preflight := httptest.NewRequest(http.MethodOptions, "/api/v2/feeds/31", nil)
	preflight.Header.Set("Origin", browserOrigin)
	preflight.Header.Set("Access-Control-Request-Method", http.MethodPatch)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, preflight)
	if response.Code != 204 || response.Header().Get("Access-Control-Allow-Methods") != http.MethodPatch {
		t.Fatalf("preflight = %d %v", response.Code, response.Header())
	}
	cookie := browserLogin(t, handler)
	body := `{"url":"https://www.instagram.com/new"}`
	response = browserRequest(handler, http.MethodPatch, "/api/v2/feeds/31", body, "", cookie)
	if response.Code != 403 || response.Body.String() != "Forbidden origin\n" {
		t.Fatalf("rename without Origin = %d %s", response.Code, response.Body.String())
	}
	response = browserRequest(handler, http.MethodPatch, "/api/v2/feeds/31", body, browserOrigin, cookie)
	if response.Code != 200 || !strings.Contains(response.Body.String(), "instagram.com/new") {
		t.Fatalf("rename with Origin = %d %s", response.Code, response.Body.String())
	}
}
