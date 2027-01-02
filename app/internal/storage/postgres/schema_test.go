package postgres

import (
	"database/sql"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestCheckSchema(t *testing.T) {
	for _, test := range []struct {
		name      string
		registry  bool
		versions  []string
		wantReady bool
	}{
		{name: "missing registry"},
		{name: "empty registry", registry: true},
		{name: "schema without grants", registry: true, versions: []string{"20260904184133", ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration}},
		{name: "grants without schema", registry: true, versions: []string{ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration}},
		{name: "schema and grants without item sync", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration}},
		{name: "item sync without browser sessions", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, ItemWatermarksMigration, FeedUpdateMigration}},
		{name: "missing watermarks migration", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, FeedUpdateMigration}},
		{name: "missing feed update grant", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, "20270101000000"}},
		{name: "required migrations", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration}, wantReady: true},
		{name: "later migrations allowed", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration, "20270101000000"}, wantReady: true},
		{name: "later version cannot replace browser sessions", registry: true, versions: []string{"20260904184133", ApplicationRolesMigration, ItemSyncMigration, ItemWatermarksMigration, FeedUpdateMigration, "20270101000000"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			database, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer database.Close()
			database.SetMaxOpenConns(1)
			if _, err := database.Exec("ATTACH DATABASE ':memory:' AS public"); err != nil {
				t.Fatal(err)
			}
			if test.registry {
				if _, err := database.Exec("CREATE TABLE public.schema_migrations (version TEXT PRIMARY KEY)"); err != nil {
					t.Fatal(err)
				}
				for _, version := range test.versions {
					if _, err := database.Exec("INSERT INTO public.schema_migrations VALUES ($1)", version); err != nil {
						t.Fatal(err)
					}
				}
			}
			if test.wantReady {
				if err := CheckSchema(t.Context(), database); err == nil {
					t.Fatal("missing watermarks accepted")
				}
				if _, err := database.Exec("CREATE TABLE public.item_change_watermarks (user_id INTEGER PRIMARY KEY, pruned_through_id BIGINT NOT NULL)"); err != nil {
					t.Fatal(err)
				}
				if err := CheckSchema(t.Context(), database); err == nil {
					t.Fatal("missing inbox deliveries accepted")
				}
				if _, err := database.Exec("CREATE TABLE public.inbox_deliveries (id, sender_user_id, feed_id, item_id, note, idempotency_key, request_hash, created_at)"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := database.Exec("PRAGMA query_only = ON"); err != nil {
				t.Fatal(err)
			}
			err = CheckSchema(t.Context(), database)
			if (err == nil) != test.wantReady {
				t.Fatalf("CheckSchema() = %v", err)
			}
			if err != nil && !strings.Contains(err.Error(), FeedUpdateMigration) {
				t.Fatalf("error does not identify required migration: %v", err)
			}
		})
	}
}
