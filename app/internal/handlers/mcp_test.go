package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	_ "github.com/jackc/pgx/v5/stdlib"
	"gkfeed/api/internal/auth"
	"gkfeed/api/internal/models"
	"gkfeed/api/internal/services"
	"gkfeed/api/internal/storage/postgres"
)

func TestMCPTools(t *testing.T) {
	for mask := 1; mask < 8; mask++ {
		p := permissions{mask&1 != 0, mask&2 != 0, mask&4 != 0}
		h := new(LibraryHandler).mcpHandler(1, p)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, mcpRequest(`"method":"tools/list"`))
		for name, want := range map[string]bool{"list_feeds": p.Read, "search_items": p.Read, "add_feeds": p.Write, "delete_feed": p.Delete} {
			if w.Code != 200 || strings.Contains(w.Body.String(), name) != want {
				t.Fatalf("%d: %s", mask, w.Body.String())
			}
		}
	}
}
func mcpRequest(method string) *http.Request {
	r := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,`+method+`}`))
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("Content-Type", "application/json")
	return r
}

func TestMCPPostgres(t *testing.T) {
	dsn := os.Getenv("MCP_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable migrated PostgreSQL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var uid int
	if err := db.QueryRow("INSERT INTO users(name) VALUES ('mcp-test') RETURNING id").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM users WHERE id=$1", uid)
	defer db.Exec("DELETE FROM feed WHERE user_id=$1", uid)
	k := MCPKeys{db}
	manage := func(method, id, body string) string {
		r := httptest.NewRequest(method, "/", strings.NewReader(body))
		r = mux.SetURLVars(r, map[string]string{"key": id})
		w := httptest.NewRecorder()
		k.Manage(w, r.WithContext(auth.WithUser(r.Context(), models.User{ID: uid})))
		if w.Code >= 300 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	var created struct{ Secret string }
	if err := json.Unmarshal([]byte(manage("POST", "", `{"name":"agent","days":7,"write":true,"delete":true}`)), &created); err != nil {
		t.Fatal(err)
	}
	var keys []keyInfo
	if err := json.Unmarshal([]byte(manage("GET", "", "")), &keys); err != nil || len(keys) != 1 {
		t.Fatal(err)
	}
	id := keys[0].ID
	endpoint := k.Endpoint(NewLibraryHandler(postgres.NewFeedRepository(db), postgres.NewItemRepository(db), nil, services.NewFeedCreator("")), nil)
	call := func(method string, status int) string {
		r := mcpRequest(method)
		r.Header.Set("Authorization", "Bearer "+created.Secret)
		w := httptest.NewRecorder()
		endpoint.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	manage("PATCH", id, `{"write":true}`)
	if out := call(`"method":"tools/call","params":{"name":"delete_feed","arguments":{"id":1}}`, 200); !strings.Contains(out, "error") {
		t.Fatal(out)
	}
	add := `"method":"tools/call","params":{"name":"add_feeds","arguments":{"feeds":[{"url":"https://www.instagram.com/test","title":"Test","type":"inst"},{"url":"bad"}]}}`
	for range 2 {
		if out := call(add, 200); !strings.Contains(out, "subscribed") || !strings.Contains(out, "invalid") || strings.Contains(out, "Created") {
			t.Fatal(out)
		}
	}
	manage("PATCH", id, `{"read":true,"write":true}`)
	if out := call(add, 200); !strings.Contains(out, `Created\":false`) {
		t.Fatal(out)
	}
	manage("DELETE", id, "")
	call(`"method":"tools/list"`, 401)
}
