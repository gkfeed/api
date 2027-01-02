package postgres

import (
	"context"
	"database/sql"
	"fmt"
)

// ApplicationRolesMigration includes the canonical schema and application grants.
const ApplicationRolesMigration = "20260905082946"
const ItemSyncMigration = "20260927071753"
const BrowserSessionsMigration = "20261012101552"
const ItemWatermarksMigration = "20261217135116"

// FeedUpdateMigration grants UPDATE (url, title) on feed.
const FeedUpdateMigration = "20261230180407"

func CheckSchema(ctx context.Context, database *sql.DB) error {
	var ready bool
	err := database.QueryRowContext(ctx, `SELECT EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $1
 ) AND EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $2
 ) AND EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $3
 ) AND EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $4
 ) AND EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $5
 ) AND EXISTS (
  SELECT 1 FROM public.schema_migrations WHERE version = $6
 )`, "20260904184133", ApplicationRolesMigration, ItemSyncMigration, BrowserSessionsMigration, ItemWatermarksMigration, FeedUpdateMigration).Scan(&ready)
	if err != nil {
		return fmt.Errorf("check infra migration %s: %w", FeedUpdateMigration, err)
	}
	if !ready {
		return fmt.Errorf("required infra migrations through %s are not applied", FeedUpdateMigration)
	}
	for _, table := range []struct{ name, columns string }{
		{"item_change_watermarks", "user_id, pruned_through_id"},
		{"inbox_deliveries", "id, sender_user_id, feed_id, item_id, note, idempotency_key, request_hash, created_at"},
	} {
		rows, err := database.QueryContext(ctx, "SELECT "+table.columns+" FROM public."+table.name+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("check infra table %s: %w", table.name, err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("check infra table %s: %w", table.name, err)
		}
	}
	return nil
}
