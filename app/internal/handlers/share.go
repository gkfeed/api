package handlers

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"gkfeed/api/internal/library"
)

type shareItemRequest struct {
	ItemID          int     `json:"item_id"`
	RecipientUserID int     `json:"recipient_user_id"`
	Note            *string `json:"note"`
}

type shareItemResponse struct {
	deliveryDTO
	RecipientUserID int `json:"recipient_user_id"`
	ItemID          int `json:"item_id"`
	FeedID          int `json:"feed_id"`
}

// @Summary      Share an item into another user's Inbox feed
// @Description  Atomically copies an owned item into the recipient's existing Inbox. The copy is an ordinary item of that feed. Network retries must reuse Idempotency-Key.
// @Tags         items
// @Accept       json
// @Produce      json,plain
// @Param        Idempotency-Key header string true "Client-generated retry key, 1 to 200 bytes"
// @Param        share body shareItemRequest true "Item, recipient and an optional note of at most 500 characters"
// @Security     BasicAuth
// @Security     BearerAuth
// @Security     BrowserSession
// @Success      200 {object} shareItemResponse "Retry of an earlier share"
// @Success      201 {object} shareItemResponse
// @Failure      400
// @Failure      401
// @Failure      403 {string} string "The recipient is the sender, or the browser-session Origin policy rejected the request"
// @Failure      404 {string} string "The item is missing or foreign, or the recipient has no Inbox"
// @Failure      409 {string} string "Idempotency-Key was used for a different request"
// @Failure      422
// @Failure      500
// @Router       /api/v1/shares [post]
func (h *LibraryHandler) HandleShareItem(w http.ResponseWriter, r *http.Request) {
	user, ok := authenticatedUser(w, r)
	if !ok {
		return
	}
	idempotencyKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempotencyKey == "" || len(idempotencyKey) > 200 {
		http.Error(w, "Idempotency-Key must contain 1 to 200 characters", http.StatusBadRequest)
		return
	}
	var input shareItemRequest
	if !decodeJSON(w, r, &input) {
		return
	}
	if input.ItemID <= 0 || input.RecipientUserID <= 0 {
		http.Error(w, "item_id and recipient_user_id must be positive", http.StatusUnprocessableEntity)
		return
	}
	if input.Note != nil && utf8.RuneCountInString(*input.Note) > 500 {
		http.Error(w, "note must not exceed 500 characters", http.StatusUnprocessableEntity)
		return
	}
	if input.RecipientUserID == user.ID {
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}

	share, err := h.items.Share(r.Context(), user.ID, library.ShareInput{
		ItemID: input.ItemID, RecipientUserID: input.RecipientUserID, Note: input.Note, IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		writeLibraryError(w, err)
		return
	}
	if share.Created {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
	}
	writeJSON(w, shareItemResponse{
		deliveryDTO: deliveryDTO(share.Delivery), RecipientUserID: input.RecipientUserID, ItemID: share.ItemID, FeedID: share.FeedID,
	})
}
