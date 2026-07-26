package fastwork

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// GraphQLError is one entry from a GraphQL errors array.
type GraphQLError struct {
	Message string `json:"message"`
	Path    []any  `json:"path,omitempty"`
}

// GraphQLErrors is returned when the endpoint reports query-level errors.
type GraphQLErrors []GraphQLError

func (g GraphQLErrors) Error() string {
	msgs := make([]string, 0, len(g))
	for _, e := range g {
		msgs = append(msgs, e.Message)
	}
	return "graphql: " + strings.Join(msgs, "; ")
}

// GraphQL posts a query to /graphql and decodes the data field into out.
func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any, out any) (json.RawMessage, error) {
	payload := map[string]any{"query": query}
	if variables == nil {
		variables = map[string]any{}
	}
	payload["variables"] = variables

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors GraphQLErrors   `json:"errors"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/graphql", payload, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.Errors) > 0 {
		return envelope.Data, envelope.Errors
	}
	if out != nil {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return envelope.Data, fmt.Errorf("graphql: decode data: %w", err)
		}
	}
	return envelope.Data, nil
}

// Notification is one entry from the notification service.
type Notification struct {
	CreatedAt    string `json:"createdAt"`
	ResourceID   string `json:"resourceId"`
	ResourceCode string `json:"resourceCode"`
	ResourceType string `json:"resourceType"`
	Event        string `json:"event"`
	Header       string `json:"header"`
	Body         string `json:"body"`
	Seen         bool   `json:"seen"`
	URL          string `json:"url"`
}

// NotificationFeed is the payload of NotificationService/GetNotification.
type NotificationFeed struct {
	ID        string         `json:"id"`
	CreatedAt string         `json:"createdAt"`
	UpdatedAt string         `json:"updatedAt"`
	List      []Notification `json:"list"`
}

// Notifications fetches the notification feed (order events included).
func (c *Client) Notifications(ctx context.Context) (*NotificationFeed, error) {
	var feed NotificationFeed
	_, err := c.API(ctx, http.MethodPost, "/v3/fastwork.NotificationService/GetNotification", map[string]any{}, &feed)
	if err != nil {
		return nil, fmt.Errorf("notifications: %w", err)
	}
	return &feed, nil
}

// MarkNotificationsSeen marks the feed as seen.
func (c *Client) MarkNotificationsSeen(ctx context.Context) error {
	_, err := c.API(ctx, http.MethodPost, "/v3/fastwork.NotificationService/SetSeenNotification", map[string]any{}, nil)
	if err != nil {
		return fmt.Errorf("mark notifications seen: %w", err)
	}
	return nil
}

// MyServices lists the seller's own products/services.
func (c *Client) MyServices(ctx context.Context) (json.RawMessage, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/api/v4/product.getMyServices", map[string]any{}, &envelope); err != nil {
		return nil, fmt.Errorf("my services: %w", err)
	}
	return envelope.Data, nil
}
