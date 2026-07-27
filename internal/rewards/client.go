// Package rewards talks to Fastwork Rewards (rewards.fastwork.id/api): point
// balance, missions, claiming points, and the redemption catalog.
package rewards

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

// Defaults captured from the rewards web app.
const (
	DefaultAPIBase = "https://rewards.fastwork.id/api"
	DefaultOrigin  = "https://rewards.fastwork.id"
	// AccessTokenCookie is the cookie the rewards app authenticates with.
	AccessTokenCookie = "accessToken"
)

// Operations exposed by the rewards backend.
const (
	opPoints      = "points.getByUser"
	opEnroll      = "points.enroll"
	opEarnHistory = "points.listEarnHistory"
	opBurnHistory = "points.listBurnHistory"
	opMissions    = "missions.list"
	opChallenge   = "missions.challenge"
	opRewards     = "rewards.list"
	opRedeem      = "rewards.redeem"
	opUserOnline  = "user.online"
)

// TokenSource supplies the access token used as the rewards cookie.
type TokenSource interface {
	AccessToken() string
}

// Config points the client at the rewards backend.
type Config struct {
	APIBase   string
	Origin    string
	UserAgent string
	Timeout   time.Duration
}

// DefaultConfig returns defaults with environment overrides.
func DefaultConfig() Config {
	return Config{
		APIBase: envOr("FASTWORK_REWARDS_API_BASE", DefaultAPIBase),
		Origin:  envOr("FASTWORK_REWARDS_ORIGIN", DefaultOrigin),
		Timeout: 30 * time.Second,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// APIError is the rewards error envelope. The backend answers HTTP 200 with
// ok=false for business errors, so this covers both cases.
type APIError struct {
	StatusCode int
	Op         string
	Code       string
	Detail     string
}

func (e *APIError) Error() string {
	parts := []string{"rewards " + e.Op}
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	}
	if e.Code == "" && e.Detail == "" {
		parts = append(parts, fmt.Sprintf("http %d", e.StatusCode))
	}
	return strings.Join(parts, ": ")
}

// AlreadyCompleted reports a mission that was already claimed.
func (e *APIError) AlreadyCompleted() bool {
	return e.Code == "MISSIONS_ALREADY_COMPLETED_BY_USER"
}

// Client is a rewards API client.
type Client struct {
	cfg    Config
	http   *http.Client
	tokens TokenSource
}

// New builds a rewards client.
func New(cfg Config, tokens TokenSource) (*Client, error) {
	if tokens == nil {
		return nil, errors.New("rewards: nil token source")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	if cfg.Origin == "" {
		cfg.Origin = DefaultOrigin
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	return &Client{cfg: cfg, tokens: tokens, http: &http.Client{Timeout: cfg.Timeout}}, nil
}

// Config returns the effective config.
func (c *Client) Config() Config { return c.cfg }

// Call posts to a rewards operation and decodes result into out.
func (c *Client) Call(ctx context.Context, op string, body any, out any) error {
	if body == nil {
		body = map[string]any{}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("rewards %s: encode: %w", op, err)
	}
	target := strings.TrimSuffix(c.cfg.APIBase, "/") + "/" + strings.TrimPrefix(op, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("rewards %s: build request: %w", op, err)
	}
	token := c.tokens.AccessToken()
	if token == "" {
		return errors.New("rewards: no access token; run `fastworks login`")
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/plain, */*")
	// Cookie auth plus a same-origin Origin header, like the web app.
	req.Header.Set("cookie", AccessTokenCookie+"="+token)
	req.Header.Set("origin", c.cfg.Origin)
	req.Header.Set("referer", c.cfg.Origin+"/earn")
	if c.cfg.UserAgent != "" {
		req.Header.Set("user-agent", c.cfg.UserAgent)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("rewards %s: %w", op, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("rewards %s: read response: %w", op, err)
	}

	var envelope struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  struct {
			Code   string `json:"code"`
			Detail any    `json:"detail"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		if resp.StatusCode >= 400 {
			return &APIError{StatusCode: resp.StatusCode, Op: op, Detail: truncate(string(raw), 200)}
		}
		return fmt.Errorf("rewards %s: decode: %w", op, err)
	}
	if !envelope.OK {
		apiErr := &APIError{StatusCode: resp.StatusCode, Op: op, Code: envelope.Error.Code}
		switch detail := envelope.Error.Detail.(type) {
		case string:
			apiErr.Detail = detail
		case nil:
		default:
			if encoded, err := json.Marshal(detail); err == nil {
				apiErr.Detail = string(encoded)
			}
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	if len(envelope.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, out); err != nil {
		return fmt.Errorf("rewards %s: decode result: %w", op, err)
	}
	return nil
}

// Points is the point balance for the session user.
type Points struct {
	Points             int    `json:"points"`
	PointsValue        int    `json:"points_value"`
	ExpiringPoints     int    `json:"expiring_points"`
	ExpiringPointsDate string `json:"expiring_points_date"`
	UserID             string `json:"user_id"`
}

// Points returns the current balance. It also enrolls the user on first use.
func (c *Client) Points(ctx context.Context) (*Points, error) {
	var points Points
	if err := c.Call(ctx, opPoints, nil, &points); err != nil {
		return nil, err
	}
	return &points, nil
}

// Enroll joins the rewards program, returning the balance.
func (c *Client) Enroll(ctx context.Context) (*Points, error) {
	var points Points
	if err := c.Call(ctx, opEnroll, nil, &points); err != nil {
		return nil, err
	}
	return &points, nil
}

// Mission is one point-earning task.
type Mission struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Category    string `json:"category"`
	Description string `json:"description"`
	Points      int    `json:"points"`
	Active      bool   `json:"active"`
	Perpetual   bool   `json:"perpetual"`
	Sort        int    `json:"sort"`
	StartedAt   string `json:"started_at"`
	EndedAt     string `json:"ended_at"`
	// Completed mirrors user_challenge_completed from the API.
	Completed bool `json:"user_challenge_completed"`
}

// Claimed reports whether the session user already completed the mission.
func (m Mission) Claimed() bool { return m.Completed }

// Missions lists available missions with their claim state.
func (c *Client) Missions(ctx context.Context) ([]Mission, error) {
	var missions []Mission
	if err := c.Call(ctx, opMissions, nil, &missions); err != nil {
		return nil, err
	}
	return missions, nil
}

// ClaimResult is the outcome of one claim attempt.
type ClaimResult struct {
	MissionID string          `json:"mission_id"`
	Name      string          `json:"name,omitempty"`
	Points    int             `json:"points,omitempty"`
	Claimed   bool            `json:"claimed"`
	Reason    string          `json:"reason,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
}

// ClaimMission claims the points of one mission.
func (c *Client) ClaimMission(ctx context.Context, missionID string) (json.RawMessage, error) {
	if missionID == "" {
		return nil, errors.New("claim mission: mission id is required")
	}
	var result json.RawMessage
	if err := c.Call(ctx, opChallenge, map[string]any{"mission_id": missionID}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// ClaimAll attempts every active mission that is not marked as claimed and
// reports the outcome per mission. Missions whose criteria are unmet fail
// individually without stopping the run.
func (c *Client) ClaimAll(ctx context.Context) ([]ClaimResult, error) {
	missions, err := c.Missions(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]ClaimResult, 0, len(missions))
	for _, mission := range missions {
		if !mission.Active {
			continue
		}
		outcome := ClaimResult{MissionID: mission.ID, Name: mission.Name, Points: mission.Points}
		if mission.Claimed() {
			outcome.Reason = "already claimed"
			results = append(results, outcome)
			continue
		}
		result, err := c.ClaimMission(ctx, mission.ID)
		if err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				outcome.Reason = apiErr.Error()
			} else {
				outcome.Reason = err.Error()
			}
			results = append(results, outcome)
			continue
		}
		outcome.Claimed = true
		outcome.Result = result
		results = append(results, outcome)
	}
	return results, nil
}

// HistoryEntry is one point transaction.
type HistoryEntry struct {
	Name            string `json:"name"`
	Points          int    `json:"points"`
	TransactionType string `json:"transaction_type"`
	InsertedAt      string `json:"inserted_at"`
	ExpiredAt       string `json:"expired_at"`
}

// EarnHistory lists point earnings, newest first.
func (c *Client) EarnHistory(ctx context.Context, page, pageSize int) ([]HistoryEntry, error) {
	return c.history(ctx, opEarnHistory, page, pageSize)
}

// BurnHistory lists point redemptions, newest first.
func (c *Client) BurnHistory(ctx context.Context, page, pageSize int) ([]HistoryEntry, error) {
	return c.history(ctx, opBurnHistory, page, pageSize)
}

func (c *Client) history(ctx context.Context, op string, page, pageSize int) ([]HistoryEntry, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	var entries []HistoryEntry
	if err := c.Call(ctx, op, map[string]any{"page": page, "page_size": pageSize}, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// Reward is a catalog item that points can be redeemed for.
type Reward struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	Points      int    `json:"points"`
	Active      bool   `json:"active"`
	Sort        int    `json:"sort"`
}

// Rewards lists the redemption catalog.
func (c *Client) Rewards(ctx context.Context) ([]Reward, error) {
	var rewards []Reward
	if err := c.Call(ctx, opRewards, nil, &rewards); err != nil {
		return nil, err
	}
	return rewards, nil
}

// Redeem spends points on a catalog item. Points are deducted immediately and
// the redemption cannot be reversed through the API.
func (c *Client) Redeem(ctx context.Context, rewardID string) (json.RawMessage, error) {
	if rewardID == "" {
		return nil, errors.New("redeem: reward id is required")
	}
	var result json.RawMessage
	if err := c.Call(ctx, opRedeem, map[string]any{"reward_id": rewardID}, &result); err != nil {
		return nil, err
	}
	return result, nil
}

// Ping records rewards activity for the session user.
func (c *Client) Ping(ctx context.Context, userID string) error {
	if userID == "" {
		return errors.New("ping: user id is required")
	}
	return c.Call(ctx, opUserOnline, map[string]any{"userId": userID}, nil)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
