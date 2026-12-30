package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gkfeed/api/internal/auth"
	"gkfeed/api/internal/db"
	"gkfeed/api/internal/library"
	"gkfeed/api/internal/passwordhash"
	"gkfeed/api/internal/storage/repositorytest"
)

// This opt-in suite truncates application data. Use only a disposable database
// provisioned by infra's pinned dbmate migrations. Calls must be serialized;
// each fixture resets application data, including independent change history.
func postgresFixture(t *testing.T) (*sql.DB, *sql.DB) {
	t.Helper()
	url := os.Getenv("GKFEED_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set GKFEED_TEST_DATABASE_URL to a disposable infra-provisioned PostgreSQL database")
	}
	admin, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	if err := CheckSchema(t.Context(), admin); err != nil {
		t.Fatal(err)
	}
	// Reset independent change history and retention state together.
	if _, err := admin.Exec("TRUNCATE public.users, public.item_changes, public.item_change_watermarks RESTART IDENTITY CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("INSERT INTO public.users (id, name) VALUES (1, 'owner'), (2, 'other')"); err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["role"] = "gkfeed_api"
	app := stdlib.OpenDB(*config)
	app.SetMaxOpenConns(12)
	t.Cleanup(func() { app.Close() })
	if err := CheckSchema(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	return admin, app
}

func TestPostgresFixtureIsolation(t *testing.T) {
	admin, app := postgresFixture(t)
	feed, err := NewFeedRepository(app).Add(t.Context(), 1, library.CreateFeedInput{
		Title: "fixture", Type: "rss", URL: "https://fixture.example/feed",
	})
	if err != nil {
		t.Fatal(err)
	}
	var itemID int
	if err := admin.QueryRow("INSERT INTO public.item (feed_id,title,text,date,link) VALUES ($1,'previous','','2026-01-01','') RETURNING id", feed.ID).Scan(&itemID); err != nil {
		t.Fatal(err)
	}
	items := NewItemRepository(app)
	if err := items.Delete(t.Context(), 1, itemID); err != nil {
		t.Fatal(err)
	}
	changes, err := items.Changes(t.Context(), 1, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes.Changes) != 2 {
		t.Fatalf("expected an upsert and tombstone before reset, got %#v", changes)
	}

	_, app = postgresFixture(t)
	changes, err = NewItemRepository(app).Changes(t.Context(), 1, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes.Changes) != 0 {
		t.Fatalf("fixture retained item changes: %#v", changes)
	}
}

func TestPostgresRepositoryContract(t *testing.T) {
	repositorytest.Run(t, func(t *testing.T) repositorytest.Fixture {
		admin, app := postgresFixture(t)
		return repositorytest.Fixture{
			Feeds: NewFeedRepository(app), Items: NewItemRepository(app),
			InsertItems: func(t *testing.T, feedID, count int) []int {
				t.Helper()
				ids := make([]int, count)
				for i := range count {
					err := admin.QueryRow("INSERT INTO item (feed_id,title,text,date,link) VALUES ($1,$2,'',$3,'') RETURNING id", feedID, fmt.Sprintf("item-%d", i), time.Now()).Scan(&ids[i])
					if err != nil {
						t.Fatal(err)
					}
				}
				return ids
			},
		}
	})
}

func TestPostgresAuthContract(t *testing.T) {
	admin, app := postgresFixture(t)
	users := db.NewUserRepository(app)
	credentialRepo := db.NewCredentialRepository(app)
	refreshTokens := db.NewRefreshTokenRepository(app)

	var canUpdateRefreshTokens bool
	if err := app.QueryRowContext(t.Context(), "SELECT has_table_privilege(current_user, 'public.refresh_tokens', 'UPDATE')").Scan(&canUpdateRefreshTokens); err != nil {
		t.Fatal(err)
	}
	if canUpdateRefreshTokens {
		t.Fatal("auth contract must work without UPDATE on refresh_tokens")
	}
	byName, err := users.GetUserFromDB(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	byID, err := users.GetUserFromDBByID(t.Context(), 1)
	if err != nil || byName != byID || byID.HashedPassword.Valid {
		t.Fatalf("user = %#v, %v", byID, err)
	}
	for _, password := range []string{"", "secret"} {
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.SetBasicAuth("owner", password)
		response := httptest.NewRecorder()
		auth.NewPasswordAuthenticator(db.NewUserRepository(app)).BasicAuth(func(http.ResponseWriter, *http.Request) { t.Error("accepted null password") })(response, request)
		if response.Code != 401 {
			t.Fatalf("status = %d", response.Code)
		}
	}
	hash, err := passwordhash.HashPassword("secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("UPDATE users SET hashed_password=$1 WHERE id=2", hash); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := auth.NewPasswordAuthenticator(db.NewUserRepository(app)).AuthenticatePassword(t.Context(), "other", "secret"); err != nil || !ok {
		t.Fatalf("login = %v, %v", ok, err)
	}
	credential := webauthn.Credential{ID: []byte("passkey")}
	if err := credentialRepo.AddWebAuthnCredential(t.Context(), 1, credential, "key"); err != nil {
		t.Fatal(err)
	}
	id, err := credentialRepo.GetWebAuthnUserIDByCredentialID(t.Context(), credential.ID)
	if err != nil {
		t.Fatal(err)
	}
	user, err := users.GetUserFromDBByID(t.Context(), id)
	if err != nil || user.ID != 1 || user.HashedPassword.Valid {
		t.Fatalf("passkey user = %#v, %v", user, err)
	}
	if err := credentialRepo.UpdateWebAuthnCredential(t.Context(), credential); err != nil {
		t.Fatal(err)
	}
	credentials, err := credentialRepo.GetWebAuthnCredentialsByUserID(t.Context(), 1)
	if err != nil || len(credentials) != 1 {
		t.Fatalf("credentials = %#v, %v", credentials, err)
	}
	infos, err := credentialRepo.ListUserWebAuthnCredentials(t.Context(), 1)
	if err != nil || len(infos) != 1 {
		t.Fatalf("credential infos = %#v, %v", infos, err)
	}
	tokenHash := []byte("test-token-digest")
	family := []byte("test-family")
	if err := refreshTokens.CreateAuthRefreshToken(t.Context(), 1, tokenHash, family, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	rotation, err := refreshTokens.RotateAuthRefreshToken(t.Context(), tokenHash, []byte("next-token-digest"), time.Now(), time.Now().Add(time.Hour))
	if err != nil || rotation.User.ID != 1 {
		t.Fatalf("rotation = %#v, %v", rotation, err)
	}
	if _, err := refreshTokens.RevokeAuthRefreshToken(t.Context(), []byte("next-token-digest"), time.Now()); err != nil {
		t.Fatal(err)
	}
	if ok, err := credentialRepo.DeleteWebAuthnCredential(t.Context(), credential.ID, 1); err != nil || !ok {
		t.Fatalf("delete credential = %v, %v", ok, err)
	}
	// The application role must not acquire schema ownership.
	if _, err := app.Exec("CREATE TABLE forbidden (id integer)"); err == nil {
		t.Fatal("application role can create tables")
	}
}

func TestPostgresBrowserSessionContract(t *testing.T) {
	_, app := postgresFixture(t)
	browserSessions := db.NewBrowserSessionRepository(app)

	if err := browserSessions.CheckBrowserSessionSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	hash := auth.DigestToken("browser-contract-session")
	expiry := now.Add(auth.BrowserSessionMaxTTL)
	if err := browserSessions.CreateBrowserSession(t.Context(), hash, 1, now, expiry); err != nil {
		t.Fatal(err)
	}
	user, actualExpiry, err := browserSessions.TouchBrowserSession(t.Context(), hash, now.Add(time.Hour), auth.BrowserSessionIdleTTL)
	if err != nil || user.ID != 1 || !actualExpiry.Truncate(time.Microsecond).Equal(expiry.Truncate(time.Microsecond)) {
		t.Fatalf("browser session = %#v, %v, %v", user, actualExpiry, err)
	}
	if err := browserSessions.DeleteBrowserSession(t.Context(), hash); err != nil {
		t.Fatal(err)
	}
	if _, _, err := browserSessions.TouchBrowserSession(t.Context(), hash, now.Add(2*time.Hour), auth.BrowserSessionIdleTTL); !errors.Is(err, db.ErrInvalidBrowserSession) {
		t.Fatalf("deleted browser session = %v", err)
	}
	if err := browserSessions.CreateBrowserSession(t.Context(), hash, 1, now, expiry); err != nil {
		t.Fatal(err)
	}
	if err := browserSessions.DeleteUserBrowserSessions(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := browserSessions.TouchBrowserSession(t.Context(), hash, now, auth.BrowserSessionIdleTTL); !errors.Is(err, db.ErrInvalidBrowserSession) {
		t.Fatalf("logout-all browser session = %v", err)
	}
}

func TestPostgresChangesDuringPruning(t *testing.T) {
	admin, app := postgresFixture(t)
	feed, err := NewFeedRepository(app).Add(t.Context(), 1, library.CreateFeedInput{Title: "owner", Type: "rss", URL: "https://owner.example/feed"})
	if err != nil {
		t.Fatal(err)
	}
	var id int
	if err := admin.QueryRow("INSERT INTO public.item (feed_id,title,text,date,link) VALUES ($1,'change','','2026-01-01','') RETURNING id", feed.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	prune, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer prune.Rollback()
	// Hold the delta query after it has read the watermark, then commit both
	// sides of pruning before allowing it to read the journal.
	if _, err := prune.ExecContext(ctx, "LOCK TABLE public.item_changes IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	if _, err := prune.ExecContext(ctx, `WITH removed AS (DELETE FROM public.item_changes WHERE user_id=1 RETURNING id)
 INSERT INTO public.item_change_watermarks VALUES (1,(SELECT max(id) FROM removed))`); err != nil {
		t.Fatal(err)
	}
	items := NewItemRepository(app)
	result := make(chan error, 1)
	go func() {
		page, err := items.Changes(ctx, 1, 0, 10)
		if err == nil && (len(page.Changes) != 1 || page.Changes[0].ItemID != id) {
			err = fmt.Errorf("lost in-flight change: %#v", page)
		}
		result <- err
	}()
	for {
		var blocked bool
		if err := prune.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_locks WHERE relation='public.item_changes'::regclass AND NOT granted AND pg_backend_pid()=ANY(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := prune.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if _, err := items.Changes(ctx, 1, 0, 10); !errors.Is(err, library.ErrCursorExpired) {
		t.Fatalf("after pruning: %v", err)
	}
}

// A subscription committed between the plan and the write is reported as a
// duplicate, not as a storage failure.
func TestPostgresFeedUpdateReportsConcurrentDuplicate(t *testing.T) {
	admin, app := postgresFixture(t)
	feeds := NewFeedRepository(app)
	posts, err := feeds.Add(t.Context(), 1, library.CreateFeedInput{Title: "old", Type: "inst", URL: "https://old"})
	if err != nil {
		t.Fatal(err)
	}
	stories, err := feeds.Add(t.Context(), 1, library.CreateFeedInput{Title: "old", Type: "stories", URL: "https://old"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = feeds.Update(t.Context(), 1, func(stored []library.Feed) ([]library.Feed, error) {
		if _, err := admin.Exec("INSERT INTO feed (title,type,url,user_id) VALUES ('new','inst','https://new',1)"); err != nil {
			return nil, err
		}
		for i := range stored {
			stored[i].URL = "https://new"
		}
		return stored, nil
	})
	if !errors.Is(err, library.ErrFeedExists) {
		t.Fatalf("Update() error = %v", err)
	}
	for _, want := range []library.Feed{posts.Feed, stories.Feed} {
		if got, err := feeds.Get(t.Context(), 1, want.ID); err != nil || got != want {
			t.Fatalf("feed after conflict = %#v, %v; want %#v", got, err, want)
		}
	}
}
