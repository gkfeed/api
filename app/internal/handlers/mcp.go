package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gkfeed/api/internal/library"
	"gkfeed/api/internal/services"
)

type resourceID struct {
	ID int `json:"id"`
}
type itemFilter struct {
	Feed   int  `json:"feed_id,omitempty"`
	Cursor *int `json:"cursor,omitempty"`
	Limit  int  `json:"limit,omitempty"`
}
type searchFilter struct {
	itemFilter
	Query string `json:"query"`
}
type subscriptions struct {
	Feeds []createFeedsDTO `json:"feeds"`
}

func tool[T any](s *mcp.Server, name, description string, run func(context.Context, T) (any, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: description}, func(ctx context.Context, _ *mcp.CallToolRequest, input T) (*mcp.CallToolResult, any, error) {
		value, err := run(ctx, input)
		if err != nil {
			return nil, nil, errors.New("Operation failed. Check the arguments and resource ID.")
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil, nil
	})
}

func (h *LibraryHandler) mcpHandler(user int, p permissions) http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "gkfeed", Version: "1.0.0"}, nil)
	if p.Read {
		tool(s, "list_feeds", "List your subscriptions.", func(ctx context.Context, _ struct{}) (any, error) { return h.service.ListFeeds(ctx, user) })
		tool(s, "get_feed", "Get one subscription.", func(ctx context.Context, in resourceID) (any, error) { return h.feeds.Get(ctx, user, in.ID) })
		tool(s, "get_item", "Get one publication and its source.", func(ctx context.Context, in resourceID) (any, error) { return h.items.Get(ctx, user, in.ID) })
		page := func(ctx context.Context, in itemFilter) (library.Page, error) {
			if in.Limit == 0 {
				in.Limit = 20
			}
			if in.Feed < 0 || in.Limit > 100 {
				return library.Page{}, errors.New("invalid filter")
			}
			return h.service.ListItemsPage(ctx, user, in.Feed, in.Cursor, in.Limit)
		}
		tool(s, "list_items", "List items newest ID first. Optional feed_id and limit (1–100). Pass NextCursor as cursor for more.", func(ctx context.Context, in itemFilter) (any, error) { return page(ctx, in) })
		tool(s, "search_items", "Search title and text in one page of up to 100 items. Follow NextCursor even on empty pages until null.", func(ctx context.Context, in searchFilter) (any, error) {
			q := strings.ToLower(strings.TrimSpace(in.Query))
			if q == "" {
				return nil, errors.New("missing query")
			}
			if in.Limit == 0 {
				in.Limit = 100
			}
			result, err := page(ctx, in.itemFilter)
			if err != nil {
				return nil, err
			}
			matches := []library.Item{}
			for _, item := range result.Items {
				if strings.Contains(strings.ToLower(item.Title), q) || strings.Contains(strings.ToLower(item.Text), q) {
					matches = append(matches, item)
				}
			}
			result.Items = matches
			return result, nil
		})
	}
	if p.Write {
		tool(s, "list_feed_types", "List supported subscription types.", func(context.Context, struct{}) (any, error) { return library.FeedTypeOptions(), nil })
		tool(s, "add_feeds", "Subscribe to 1–50 profile or feed URLs in order. Convert handles to absolute URLs first. Ask about ambiguous handles. Omit type for detection (Instagram defaults to posts and stories), or specify type or types. Each URL succeeds independently.", func(ctx context.Context, in subscriptions) (any, error) {
			if len(in.Feeds) < 1 || len(in.Feeds) > 50 {
				return nil, errors.New("invalid batch size")
			}
			results := make([]any, len(in.Feeds))
			var wg sync.WaitGroup
			// Bound simultaneous metadata requests while preserving input order.
			for offset := 0; offset < min(5, len(results)); offset++ {
				wg.Go(func() {
					for i := offset; i < len(results); i += 5 {
						results[i] = h.subscribe(ctx, user, in.Feeds[i], p.Read)
					}
				})
			}
			wg.Wait()
			return results, nil
		})
	}
	if p.Delete {
		tool(s, "delete_feed", "Remove one subscription and its items by ID.", func(ctx context.Context, in resourceID) (any, error) {
			return "deleted", h.feeds.Delete(ctx, user, in.ID)
		})
		tool(s, "delete_item", "Remove one publication by ID.", func(ctx context.Context, in resourceID) (any, error) {
			return "deleted", h.items.Delete(ctx, user, in.ID)
		})
	}
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func (h *LibraryHandler) subscribe(parent context.Context, user int, in createFeedsDTO, read bool) any {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	feeds, err := h.creator.Prepare(ctx, library.CreateFeedsInput{URL: in.URL, Type: in.Type, Types: in.Types, Title: in.Title})
	if err != nil {
		switch {
		case errors.Is(err, services.ErrInvalidCreation):
			return "invalid URL or feed type"
		case errors.Is(err, services.ErrChannelUnresolved):
			return "YouTube channel not resolved"
		case ctx.Err() != nil:
			return "resolution timed out"
		default:
			return "detection failed, specify a feed type"
		}
	}
	results, err := h.feeds.AddBatch(ctx, user, feeds)
	if err != nil {
		return "could not save subscription"
	}
	if !read {
		return "subscribed"
	}
	return results
}
