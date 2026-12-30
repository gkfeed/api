package handlers

import (
	"errors"
	"net/http"

	"gkfeed/api/internal/library"
	"gkfeed/api/internal/services"
)

type renameFeedDTO struct {
	URL string `json:"url" binding:"required" example:"https://www.instagram.com/new_name"`
}

// @Summary      Replace a renamed Instagram profile
// @Description  Moves an owned Instagram feed to the profile's new URL and keeps its ID and items. All of the user's feeds for the old profile change in one transaction, usually inst and stories. The URL is normalized as in feed creation. A title changes only if it matched the old profile name, ignoring case. Repeating the request returns the same feeds without changes.
// @Tags         feeds
// @Accept       json
// @Produce      json,plain
// @Param        id path int true "Positive feed ID" minimum(1)
// @Param        feed body renameFeedDTO true "New Instagram profile URL"
// @Security     BasicAuth
// @Security     BearerAuth
// @Security     BrowserSession
// @Success      200 {array} feedDTO "All feeds of the renamed profile, in feed list order"
// @Failure      400 {object} ResourceError "invalid_id: ID must be a positive integer within the server's integer range; invalid_rename: malformed body, or the feed or the URL is not an Instagram profile"
// @Failure      401 {object} ResourceError "unauthorized: missing or invalid credentials"
// @Failure      403 {string} string "Browser-session Origin policy rejected the request; response is text/plain"
// @Failure      404 {object} ResourceError "not_found: feed is missing or belongs to another user"
// @Failure      405 {object} ResourceError "method_not_allowed: use GET, PATCH or DELETE on this path"
// @Failure      409 {object} ResourceError "conflict: a feed of the same type already uses the new profile; nothing was changed"
// @Failure      500 {object} ResourceError "internal_error: request failed"
// @Header       401 {string} WWW-Authenticate "Basic authentication challenge for realm Restricted"
// @Header       405 {string} Allow "GET, PATCH, DELETE"
// @Router       /api/v2/feeds/{id} [patch]
func (h *LibraryHandler) HandleRenameFeed(w http.ResponseWriter, r *http.Request) {
	user, ok := authenticatedUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var input renameFeedDTO
	if err := readJSON(w, r, &input); err != nil {
		writeResourceError(w, http.StatusBadRequest, "invalid_rename", err.Error())
		return
	}
	plan, err := services.RenameInstagramProfile(id, input.URL)
	var feeds []library.Feed
	if err == nil {
		feeds, err = h.feeds.Update(r.Context(), user.ID, plan)
	}
	switch {
	case errors.Is(err, services.ErrInvalidRename):
		writeResourceError(w, http.StatusBadRequest, "invalid_rename", err.Error())
	case errors.Is(err, library.ErrFeedExists):
		writeResourceError(w, http.StatusConflict, "conflict", "A feed of the same type already uses this profile")
	case err != nil:
		writeLibraryError(w, err)
	default:
		writeJSON(w, feedDTOs(feeds))
	}
}
