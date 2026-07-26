package fastwork

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// OrderStatus values used by POST /api/v4/user/{userId}/my-orders. The seller
// order page requests status 2 for the "selling order" tab and status 4 for the
// "waiting for approval" tab.
type OrderStatus int

const (
	OrderStatusSelling            OrderStatus = 2
	OrderStatusWaitingForApproval OrderStatus = 4
)

// ParseOrderStatus maps a CLI label or number to an order status.
func ParseOrderStatus(value string) (OrderStatus, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "selling", "active", "2":
		return OrderStatusSelling, nil
	case "approval", "waiting", "waiting-for-approval", "4":
		return OrderStatusWaitingForApproval, nil
	}
	var status int
	if _, err := fmt.Sscanf(value, "%d", &status); err == nil {
		return OrderStatus(status), nil
	}
	return 0, fmt.Errorf("unknown order status %q: use selling, approval, or a numeric status", value)
}

// Pagination is the metadata block returned by list endpoints.
type Pagination struct {
	Page       int `json:"page"`
	PageSize   int `json:"page_size"`
	TotalItems int `json:"total_items"`
	TotalPages int `json:"total_pages"`
}

// OrderList is a page of orders. Order payload fields are kept as raw JSON
// because the shape is not documented; callers decode what they need.
type OrderList struct {
	Data     []json.RawMessage `json:"data"`
	Metadata Pagination        `json:"metadata"`
}

// OrderListOptions selects a page of orders.
type OrderListOptions struct {
	Status   OrderStatus
	Page     int
	PageSize int
}

// MyOrders lists orders for a user id. An empty userID falls back to the
// session user.
func (c *Client) MyOrders(ctx context.Context, userID string, opts OrderListOptions) (*OrderList, error) {
	if userID == "" {
		userID = c.Session().UserID
	}
	if userID == "" {
		return nil, ErrNoSession
	}
	if opts.Status == 0 {
		opts.Status = OrderStatusSelling
	}
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 {
		opts.PageSize = 10
	}

	var list OrderList
	_, err := c.API(ctx, http.MethodPost, "/api/v4/user/"+userID+"/my-orders", map[string]any{
		"page":      opts.Page,
		"page_size": opts.PageSize,
		"status":    int(opts.Status),
	}, &list)
	if err != nil {
		return nil, fmt.Errorf("my orders: %w", err)
	}
	return &list, nil
}
