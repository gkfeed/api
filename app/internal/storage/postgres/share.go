package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"gkfeed/api/internal/library"
)

const deliveryColumns = "inbox_deliveries.id, inbox_deliveries.sender_user_id, inbox_deliveries.note, inbox_deliveries.created_at"

// nullableDelivery scans deliveryColumns from a LEFT JOIN.
type nullableDelivery struct {
	id           *string
	senderUserID *int
	note         *string
	createdAt    *time.Time
}

func (d *nullableDelivery) columns() []any {
	return []any{&d.id, &d.senderUserID, &d.note, &d.createdAt}
}

func (d *nullableDelivery) value() *library.Delivery {
	if d.id == nil {
		return nil
	}
	return &library.Delivery{ID: *d.id, SenderUserID: *d.senderUserID, Note: d.note, CreatedAt: d.createdAt.UTC()}
}

// Share copies an owned item into the recipient's Inbox. Repeating a request
// returns its first result, even after the source or the copy was deleted.
func (r *ItemRepository) Share(ctx context.Context, userID int, input library.ShareInput) (library.ShareResult, error) {
	requestHash, err := shareRequestHash(input)
	if err != nil {
		return library.ShareResult{}, err
	}
	previous, err := r.findShare(ctx, userID, input.IdempotencyKey, requestHash)
	if !errors.Is(err, sql.ErrNoRows) {
		return previous, err
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return library.ShareResult{}, fmt.Errorf("begin share: %w", err)
	}
	defer tx.Rollback()

	result := library.ShareResult{Created: true, Delivery: library.Delivery{
		ID: uuid.NewString(), SenderUserID: userID, Note: input.Note,
		CreatedAt: time.Now().UTC().Truncate(time.Microsecond), // PostgreSQL precision
	}}
	inbox := library.InboxFeed()
	err = tx.QueryRowContext(ctx, `INSERT INTO item (feed_id, title, text, date, link)
		SELECT inbox.id, item.title, item.text, item.date, item.link
		FROM item JOIN feed ON item.feed_id = feed.id
		JOIN feed AS inbox ON inbox.user_id = $1 AND inbox.type = $2 AND inbox.url = $3
		WHERE item.id = $4 AND feed.user_id = $5
		RETURNING id, feed_id`,
		input.RecipientUserID, inbox.Type, inbox.URL, input.ItemID, userID).Scan(&result.ItemID, &result.FeedID)
	if errors.Is(err, sql.ErrNoRows) {
		return library.ShareResult{}, library.ErrNotFound
	}
	if err != nil {
		return library.ShareResult{}, fmt.Errorf("copy shared item: %w", err)
	}

	inserted, err := tx.ExecContext(ctx, `INSERT INTO inbox_deliveries
		(id, sender_user_id, feed_id, item_id, note, idempotency_key, request_hash, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (sender_user_id, idempotency_key) DO NOTHING`,
		result.ID, userID, result.FeedID, result.ItemID, input.Note, input.IdempotencyKey, requestHash, result.CreatedAt)
	if err != nil {
		return library.ShareResult{}, fmt.Errorf("insert delivery: %w", err)
	}
	count, err := inserted.RowsAffected()
	if err != nil {
		return library.ShareResult{}, fmt.Errorf("count inserted deliveries: %w", err)
	}
	if count == 0 {
		// A concurrent request with this key committed first. Drop our copy.
		if err := tx.Rollback(); err != nil {
			return library.ShareResult{}, fmt.Errorf("roll back duplicate share: %w", err)
		}
		return r.findShare(ctx, userID, input.IdempotencyKey, requestHash)
	}
	if err := tx.Commit(); err != nil {
		return library.ShareResult{}, fmt.Errorf("commit share: %w", err)
	}
	return result, nil
}

func (r *ItemRepository) findShare(ctx context.Context, userID int, key, requestHash string) (library.ShareResult, error) {
	var delivery nullableDelivery
	var result library.ShareResult
	var storedHash string
	err := r.db.QueryRowContext(ctx, "SELECT "+deliveryColumns+`, item_id, feed_id, request_hash
		FROM inbox_deliveries WHERE sender_user_id = $1 AND idempotency_key = $2`, userID, key).
		Scan(append(delivery.columns(), &result.ItemID, &result.FeedID, &storedHash)...)
	if err != nil {
		return library.ShareResult{}, fmt.Errorf("find share: %w", err)
	}
	if storedHash != requestHash {
		return library.ShareResult{}, library.ErrIdempotencyConflict
	}
	result.Delivery = *delivery.value()
	return result, nil
}

// shareRequestHash detects a reused key without recording the source item ID.
func shareRequestHash(input library.ShareInput) (string, error) {
	payload, err := json.Marshal([]any{input.ItemID, input.RecipientUserID, input.Note})
	if err != nil {
		return "", fmt.Errorf("encode share request: %w", err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(payload)), nil
}
