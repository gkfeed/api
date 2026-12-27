package handlers

import (
	"time"

	"gkfeed/api/internal/library"
)

type createFeedDTO struct {
	Title string `json:"title"`
	Type  string `json:"type"`
	URL   string `json:"url"`
}

type feedDTO struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	UserID int    `json:"userid"`
}

type itemDTO struct {
	ID     int       `json:"id"`
	FeedID int       `json:"feed_id"`
	Title  string    `json:"title"`
	Text   string    `json:"text"`
	Date   time.Time `json:"date"`
	Link   string    `json:"link"`

	Delivery *deliveryDTO `json:"delivery,omitempty"`
}

// deliveryDTO is present only on items received through a share.
type deliveryDTO struct {
	ID           string    `json:"delivery_id"`
	SenderUserID int       `json:"sender_user_id"`
	Note         *string   `json:"note,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

type itemSummaryDTO struct {
	ID     int       `json:"id"`
	FeedID int       `json:"feed_id"`
	Title  string    `json:"title"`
	Date   time.Time `json:"date"`
	Link   string    `json:"link"`

	Delivery *deliveryDTO `json:"delivery,omitempty"`
}

func toDeliveryDTO(delivery *library.Delivery) *deliveryDTO {
	if delivery == nil {
		return nil
	}
	dto := deliveryDTO(*delivery)
	return &dto
}

func itemSummaryDTOs(items []library.ItemSummary) []itemSummaryDTO {
	result := make([]itemSummaryDTO, 0, len(items))
	for _, item := range items {
		result = append(result, itemSummaryDTO{ID: item.ID, FeedID: item.FeedID, Title: item.Title, Date: item.Date, Link: item.Link, Delivery: toDeliveryDTO(item.Delivery)})
	}
	return result
}

func toFeedDTO(feed library.Feed) feedDTO {
	return feedDTO{ID: feed.ID, Title: feed.Title, Type: string(feed.Type), URL: feed.URL, UserID: feed.UserID}
}

func feedDTOs(feeds []library.Feed) []feedDTO {
	result := make([]feedDTO, 0, len(feeds))
	for _, feed := range feeds {
		result = append(result, toFeedDTO(feed))
	}
	return result
}

func toItemDTO(item library.Item) itemDTO {
	return itemDTO{ID: item.ID, FeedID: item.FeedID, Title: item.Title, Text: item.Text, Date: item.Date, Link: item.Link, Delivery: toDeliveryDTO(item.Delivery)}
}

func itemDTOs(items []library.Item) []itemDTO {
	result := make([]itemDTO, 0, len(items))
	for _, item := range items {
		result = append(result, toItemDTO(item))
	}
	return result
}
