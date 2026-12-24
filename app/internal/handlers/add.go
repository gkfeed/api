package handlers

import (
	"net/http"
	"strings"

	"gkfeed/api/internal/library"
)

// @Summary      Add feed
// @Description  Adds a new RSS/YouTube/TikTok feed for the authenticated user. Type inbox needs no title or URL and returns the user's single Inbox feed.
// @Tags         feeds
// @Accept       json
// @Produce      json,plain
// @Param        feed  body      createFeedDTO  true  "Feed to add (title, type, url)"
// @Security     BasicAuth
// @Security     BearerAuth
// @Security     BrowserSession
// @Success      200   {object}  feedMutationResponse
// @Failure      400
// @Failure      401
// @Failure      403 {string} string "Browser-session Origin policy rejected the request; response is text/plain"
// @Failure      500
// @Router       /api/v1/add [post]
func (h *LibraryHandler) HandleAddFeed(w http.ResponseWriter, r *http.Request) {
	user, ok := authenticatedUser(w, r)
	if !ok {
		return
	}

	var feedInput createFeedDTO
	if !decodeJSON(w, r, &feedInput) {
		return
	}
	feedInput.Title = strings.TrimSpace(feedInput.Title)
	feedInput.Type = strings.TrimSpace(feedInput.Type)
	feedInput.URL = strings.TrimSpace(feedInput.URL)
	input := library.CreateFeedInput{Title: feedInput.Title, Type: library.FeedType(feedInput.Type), URL: feedInput.URL}
	if input.Type == library.InboxFeedType {
		input = library.InboxFeed()
	} else if feedInput.Title == "" || feedInput.Type == "" || feedInput.URL == "" {
		http.Error(w, "title, type and url are required", http.StatusBadRequest)
		return
	}

	feed, err := h.feeds.Add(r.Context(), user.ID, input)
	if err != nil {
		writeInternalServerError(w, err)
		return
	}

	writeJSON(w, feedMutationResponse{Created: feed.Created, Item: toFeedDTO(feed.Feed)})
}
