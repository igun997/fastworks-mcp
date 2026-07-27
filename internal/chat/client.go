// Package chat talks to Fastwork's chat service (chat-api.fastwork.id): REST
// for rooms and history, Phoenix websocket for realtime events and sending.
package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// Defaults captured from the chat web app.
const (
	DefaultAPIBase    = "https://chat-api.fastwork.id/api"
	DefaultSocketBase = "wss://chat-api.fastwork.id/socket"
	DefaultReferer    = "https://chat.fastwork.id/"
	// AccessTokenCookie is the cookie the chat web app backend authenticates with.
	AccessTokenCookie = "accessToken"
)

// TokenSource supplies the current bearer token and user id.
type TokenSource interface {
	AccessToken() string
	UserID() string
}

// StaticToken is a fixed token/user pair.
type StaticToken struct {
	Token string
	User  string
}

func (s StaticToken) AccessToken() string { return s.Token }
func (s StaticToken) UserID() string      { return s.User }

// Config points the client at the chat service.
type Config struct {
	APIBase    string
	SocketBase string
	Referer    string
	UserAgent  string
	Timeout    time.Duration
}

// DefaultConfig returns defaults with environment overrides.
func DefaultConfig() Config {
	cfg := Config{
		APIBase:    envOr("FASTWORK_CHAT_API_BASE", DefaultAPIBase),
		SocketBase: envOr("FASTWORK_CHAT_SOCKET_BASE", DefaultSocketBase),
		Referer:    envOr("FASTWORK_CHAT_REFERER", DefaultReferer),
		Timeout:    30 * time.Second,
	}
	return cfg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// APIError is the chat service error envelope.
type APIError struct {
	StatusCode int
	Op         string
	Code       string `json:"code"`
	Detail     string `json:"detail"`
	Body       string
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("chat %s: http %d", e.Op, e.StatusCode)}
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Detail != "" && e.Detail != e.Code {
		parts = append(parts, e.Detail)
	}
	if e.Code == "" && e.Detail == "" && e.Body != "" {
		parts = append(parts, e.Body)
	}
	return strings.Join(parts, ": ")
}

// Client is a chat service REST client.
type Client struct {
	cfg    Config
	http   *http.Client
	tokens TokenSource
}

// New builds a chat client.
func New(cfg Config, tokens TokenSource) (*Client, error) {
	if tokens == nil {
		return nil, errors.New("chat: nil token source")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	if cfg.SocketBase == "" {
		cfg.SocketBase = DefaultSocketBase
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Client{cfg: cfg, tokens: tokens, http: &http.Client{Timeout: cfg.Timeout}}, nil
}

// Config returns the effective config.
func (c *Client) Config() Config { return c.cfg }

func (c *Client) call(ctx context.Context, op string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("chat %s: encode: %w", op, err)
	}
	url := strings.TrimSuffix(c.cfg.APIBase, "/") + "/" + strings.TrimPrefix(op, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("chat %s: build request: %w", op, err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/plain, */*")
	req.Header.Set("referer", c.cfg.Referer)
	if c.cfg.UserAgent != "" {
		req.Header.Set("user-agent", c.cfg.UserAgent)
	}
	if token := c.tokens.AccessToken(); token != "" {
		req.Header.Set("authorization", "Bearer "+token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("chat %s: %w", op, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("chat %s: read response: %w", op, err)
	}
	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode, Op: op, Body: string(raw)}
		var envelope struct {
			Errors APIError `json:"errors"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			apiErr.Code = envelope.Errors.Code
			apiErr.Detail = envelope.Errors.Detail
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("chat %s: decode: %w", op, err)
	}
	return nil
}

// Room is a chat room summary.
type Room struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	RoomType            string            `json:"room_type"`
	ReferenceCode       string            `json:"reference_code"`
	InsertedAt          string            `json:"inserted_at"`
	UpdatedAt           string            `json:"updated_at"`
	LastMessageAt       string            `json:"last_message_at"`
	UnreadMessagesCount int               `json:"unread_messages_count"`
	UnreadCount         int               `json:"unread_count"`
	IsPinned            bool              `json:"is_pinned"`
	PinnedAt            *string           `json:"pinned_at"`
	Members             []json.RawMessage `json:"members"`
	Orders              []json.RawMessage `json:"orders"`
	Data                json.RawMessage   `json:"data"`
}

// ListRoomsOptions selects a page of rooms. RoomTS is the cursor returned as
// the oldest room timestamp of the previous page.
type ListRoomsOptions struct {
	Limit   int
	RoomTS  string
	Filters map[string]any
}

// ListRooms lists chat rooms, newest activity first.
func (c *Client) ListRooms(ctx context.Context, opts ListRoomsOptions) ([]Room, error) {
	if opts.Limit <= 0 {
		opts.Limit = 25
	}
	if opts.Filters == nil {
		opts.Filters = map[string]any{}
	}
	body := map[string]any{"limit": opts.Limit, "filters": opts.Filters, "room_ts": nil}
	if opts.RoomTS != "" {
		body["room_ts"] = opts.RoomTS
	}
	var envelope struct {
		Data []Room `json:"data"`
	}
	if err := c.call(ctx, "rooms.list", body, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// RoomRef identifies a room by any of the accepted keys.
type RoomRef struct {
	RoomID        string
	OrderID       string
	OrderCode     string
	ReferenceCode string
}

func (r RoomRef) body() map[string]any {
	body := map[string]any{}
	if r.RoomID != "" {
		body["room_id"] = r.RoomID
	}
	if r.OrderID != "" {
		body["order_id"] = r.OrderID
	}
	if r.OrderCode != "" {
		body["order_code"] = r.OrderCode
	}
	if r.ReferenceCode != "" {
		body["reference_code"] = r.ReferenceCode
	}
	return body
}

// GetRoom fetches one room with its order context.
func (c *Client) GetRoom(ctx context.Context, ref RoomRef) (json.RawMessage, error) {
	body := ref.body()
	if len(body) == 0 {
		return nil, errors.New("chat rooms.get: provide room id, order id, order code, or reference code")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.call(ctx, "rooms.get", body, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// Message is one chat message.
type Message struct {
	ID          string          `json:"id"`
	RoomID      string          `json:"room_id"`
	UserID      string          `json:"user_id"`
	Message     string          `json:"message"`
	MessageType string          `json:"message_type"`
	InsertedAt  string          `json:"inserted_at"`
	UpdatedAt   string          `json:"updated_at"`
	Data        json.RawMessage `json:"data"`
}

// ListMessagesOptions controls history paging around a cursor message.
type ListMessagesOptions struct {
	PrevLimit int
	NextLimit int
	MessageID string
}

// ListMessages returns room history, oldest first as returned by the service.
func (c *Client) ListMessages(ctx context.Context, roomID string, opts ListMessagesOptions) ([]Message, error) {
	if roomID == "" {
		return nil, errors.New("chat rooms.listMessages: room id is required")
	}
	if opts.PrevLimit <= 0 && opts.NextLimit <= 0 {
		opts.PrevLimit = 50
	}
	body := map[string]any{
		"room_id":    roomID,
		"prev_limit": opts.PrevLimit,
		"next_limit": opts.NextLimit,
	}
	if opts.MessageID != "" {
		body["message_id"] = opts.MessageID
	}
	var envelope struct {
		Data []Message `json:"data"`
	}
	if err := c.call(ctx, "rooms.listMessages", body, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// MarkRead clears the unread counter for a room.
func (c *Client) MarkRead(ctx context.Context, roomID string) error {
	if roomID == "" {
		return errors.New("chat rooms.markAsRead: room id is required")
	}
	return c.call(ctx, "rooms.markAsRead", map[string]any{"room_id": roomID}, nil)
}

// UnreadCount returns the total unread message count across rooms.
func (c *Client) UnreadCount(ctx context.Context) (int, error) {
	var envelope struct {
		Data struct {
			UnreadMessagesCount int `json:"unread_messages_count"`
		} `json:"data"`
	}
	if err := c.call(ctx, "users.getUnreadMessagesCount", map[string]any{}, &envelope); err != nil {
		return 0, err
	}
	return envelope.Data.UnreadMessagesCount, nil
}

// Unsend retracts a message the session user sent.
func (c *Client) Unsend(ctx context.Context, messageID string) error {
	if messageID == "" {
		return errors.New("chat messages.unsend: message id is required")
	}
	return c.call(ctx, "messages.unsend", map[string]any{"message_id": messageID}, nil)
}
