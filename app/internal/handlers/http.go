package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/gorilla/mux"
	"gkfeed/api/internal/auth"
	"gkfeed/api/internal/library"
	"gkfeed/api/internal/models"
)

const maxRequestBodySize = 1 << 20

type FeedResolver interface {
	Resolve(context.Context, string) (library.CreateFeedInput, error)
}

type FeedPreparer interface {
	Prepare(context.Context, library.CreateFeedsInput) ([]library.CreateFeedInput, error)
}

type LibraryHandler struct {
	service  *library.Service
	feeds    library.FeedRepository
	items    library.ItemRepository
	resolver FeedResolver
	creator  FeedPreparer
}

func NewLibraryHandler(feeds library.FeedRepository, items library.ItemRepository, resolver FeedResolver, creator FeedPreparer) *LibraryHandler {
	return &LibraryHandler{service: library.NewService(feeds, items), feeds: feeds, items: items, resolver: resolver, creator: creator}
}

func authenticatedUser(w http.ResponseWriter, r *http.Request) (models.User, bool) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		http.Error(w, "No authentication provided", http.StatusUnauthorized)
		return models.User{}, false
	}

	return user, true
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
	}
}

func writeInternalServerError(w http.ResponseWriter, err error) {
	log.Printf("request failed: %v", err)
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

func writeLibraryError(w http.ResponseWriter, err error) {
	if errors.Is(err, library.ErrNotFound) {
		http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
		return
	}
	if errors.Is(err, library.ErrInboxDeletion) || errors.Is(err, library.ErrIdempotencyConflict) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	writeInternalServerError(w, err)
}

func pathID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(mux.Vars(r)["id"])
	if err != nil || id <= 0 {
		http.Error(w, "Invalid id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func queryID(w http.ResponseWriter, r *http.Request) (int, bool) {
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil || id <= 0 {
		http.Error(w, "Invalid id", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, destination any) bool {
	if err := readJSON(w, r, destination); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// readJSON returns errors whose text is safe to send to the client.
func readJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodySize)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	if err := decoder.Decode(destination); err != nil {
		return errors.New("Invalid request body")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("Request body must contain one JSON object")
	}
	return nil
}
