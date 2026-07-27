// Package jobboard talks to Fastwork's jobboard (jobboard-api.fastwork.id):
// browsing posted jobs and bidding on them with freelance offers.
package jobboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Defaults captured from the jobboard web app.
const (
	DefaultAPIBase = "https://jobboard-api.fastwork.id/api"
	DefaultOrigin  = "https://jobboard.fastwork.id"
	// DefaultUploadBase hosts the brief upload endpoint, which lives on the
	// main API rather than the jobboard API.
	DefaultUploadBase = "https://api.fastwork.id"
)

// Bid field limits enforced by the offer form.
const (
	MinDescriptionChars = 100
	MaxDescriptionChars = 2000
	MaxBriefBytes       = 10 << 20
)

// TokenSource supplies the bearer token used by the jobboard API.
type TokenSource interface {
	AccessToken() string
}

// Config points the client at the jobboard.
type Config struct {
	APIBase    string
	UploadBase string
	Origin     string
	UserAgent  string
	Timeout    time.Duration
}

// DefaultConfig returns defaults with environment overrides.
func DefaultConfig() Config {
	return Config{
		APIBase:    envOr("FASTWORK_JOBBOARD_API_BASE", DefaultAPIBase),
		UploadBase: envOr("FASTWORK_API_BASE", DefaultUploadBase),
		Origin:     envOr("FASTWORK_JOBBOARD_ORIGIN", DefaultOrigin),
		Timeout:    30 * time.Second,
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// APIError is the jobboard error envelope.
type APIError struct {
	StatusCode int
	Op         string
	Detail     string
	Body       string
}

func (e *APIError) Error() string {
	parts := []string{fmt.Sprintf("jobboard %s: http %d", e.Op, e.StatusCode)}
	if e.Detail != "" {
		parts = append(parts, e.Detail)
	} else if e.Body != "" {
		parts = append(parts, truncate(e.Body, 300))
	}
	return strings.Join(parts, ": ")
}

// Client is a jobboard API client.
type Client struct {
	cfg    Config
	http   *http.Client
	tokens TokenSource
}

// New builds a jobboard client.
func New(cfg Config, tokens TokenSource) (*Client, error) {
	if tokens == nil {
		return nil, errors.New("jobboard: nil token source")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = DefaultAPIBase
	}
	if cfg.UploadBase == "" {
		cfg.UploadBase = DefaultUploadBase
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

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) error {
	target := strings.TrimSuffix(c.cfg.APIBase, "/") + "/" + strings.TrimPrefix(path, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("jobboard %s: encode: %w", path, err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return fmt.Errorf("jobboard %s: build request: %w", path, err)
	}
	token := c.tokens.AccessToken()
	if token == "" {
		return errors.New("jobboard: no access token; run `fastworks login`")
	}
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("accept", "application/json, text/plain, */*")
	req.Header.Set("origin", c.cfg.Origin)
	req.Header.Set("referer", c.cfg.Origin+"/")
	if body != nil {
		req.Header.Set("content-type", "application/json")
	}
	if c.cfg.UserAgent != "" {
		req.Header.Set("user-agent", c.cfg.UserAgent)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("jobboard %s: %w", path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("jobboard %s: read response: %w", path, err)
	}
	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode, Op: path, Body: string(raw)}
		var envelope struct {
			Errors struct {
				Detail any `json:"detail"`
			} `json:"errors"`
		}
		if json.Unmarshal(raw, &envelope) == nil && envelope.Errors.Detail != nil {
			switch detail := envelope.Errors.Detail.(type) {
			case string:
				apiErr.Detail = detail
			default:
				if encoded, err := json.Marshal(detail); err == nil {
					apiErr.Detail = string(encoded)
				}
			}
		}
		return apiErr
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("jobboard %s: decode: %w", path, err)
	}
	return nil
}

// Meta is the pagination block returned by list endpoints.
type Meta struct {
	PageSize    int `json:"page_size"`
	CurrentPage int `json:"current_page"`
	TotalCount  int `json:"total_count"`
	TotalPages  int `json:"total_pages"`
}

// Job is one posted job. Fields not modelled here stay in Raw.
type Job struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	Type        string `json:"type"`
	Kind        string `json:"kind"`
	// Budget arrives as a number or a numeric string depending on the job.
	Budget             json.Number     `json:"budget"`
	BusinessType       string          `json:"business_type"`
	DeadlineAt         string          `json:"deadline_at"`
	ExpiredAt          string          `json:"expired_at"`
	InsertedAt         string          `json:"inserted_at"`
	FreelanceOffers    int             `json:"freelance_offers_count"`
	AlreadyOffered     bool            `json:"already_offered"`
	IsOwner            bool            `json:"is_owner"`
	IsFastworkPick     bool            `json:"is_fastwork_pick"`
	RequireEnglish     bool            `json:"require_english_speaker"`
	Tag                Tag             `json:"tag"`
	UserID             string          `json:"user_id"`
	UserProfile        json.RawMessage `json:"user_profile"`
	CompanyDisplayName *string         `json:"company_display_name"`
	BriefURL           *string         `json:"brief_url"`
	Files              json.RawMessage `json:"files"`
}

// Tag is a job category.
type Tag struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Sort int    `json:"sort"`
}

// JobList is a page of jobs.
type JobList struct {
	Data []Job `json:"data"`
	Meta Meta  `json:"meta"`
}

// ListJobsOptions selects and filters a page of jobs. Kind defaults to
// "standard", which is what the web app requests.
type ListJobsOptions struct {
	Page      int
	PageSize  int
	Kind      string
	TagID     string
	OrderBy   string
	Direction string
	// Search matches title and description locally; the API has no text filter,
	// so pages are scanned until PageSize matches are collected.
	Search string
	// MaxSearchPages caps the local scan. Defaults to 10.
	MaxSearchPages int
	// Filters adds raw filters as field/value pairs.
	Filters map[string]string
}

// ListJobs returns a page of open jobs, newest first by default. When Search is
// set, matching is done locally across several pages because the API rejects
// unknown filter fields.
func (c *Client) ListJobs(ctx context.Context, opts ListJobsOptions) (*JobList, error) {
	if opts.Search != "" {
		return c.searchJobs(ctx, opts)
	}
	return c.listJobsPage(ctx, opts)
}

func (c *Client) searchJobs(ctx context.Context, opts ListJobsOptions) (*JobList, error) {
	needle := strings.ToLower(opts.Search)
	wanted := opts.PageSize
	if wanted <= 0 {
		wanted = 20
	}
	maxPages := opts.MaxSearchPages
	if maxPages <= 0 {
		maxPages = 10
	}

	scan := opts
	scan.Search = ""
	scan.PageSize = 50
	matches := make([]Job, 0, wanted)
	meta := Meta{PageSize: wanted, CurrentPage: 1}

	for page := 1; page <= maxPages; page++ {
		scan.Page = page
		list, err := c.listJobsPage(ctx, scan)
		if err != nil {
			return nil, err
		}
		meta.TotalCount = list.Meta.TotalCount
		for _, job := range list.Data {
			if strings.Contains(strings.ToLower(job.Title), needle) ||
				strings.Contains(strings.ToLower(job.Description), needle) {
				matches = append(matches, job)
				if len(matches) >= wanted {
					meta.TotalPages = 1
					return &JobList{Data: matches, Meta: meta}, nil
				}
			}
		}
		if page >= list.Meta.TotalPages {
			break
		}
	}
	meta.TotalPages = 1
	return &JobList{Data: matches, Meta: meta}, nil
}

func (c *Client) listJobsPage(ctx context.Context, opts ListJobsOptions) (*JobList, error) {
	if opts.Page <= 0 {
		opts.Page = 1
	}
	if opts.PageSize <= 0 {
		opts.PageSize = 20
	}
	if opts.OrderBy == "" {
		opts.OrderBy = "inserted_at"
	}
	if opts.Direction == "" {
		opts.Direction = "desc"
	}
	if opts.Kind == "" {
		opts.Kind = "standard"
	}

	query := url.Values{}
	query.Set("page", strconv.Itoa(opts.Page))
	query.Set("page_size", strconv.Itoa(opts.PageSize))
	query.Add("order_by[]", opts.OrderBy)
	query.Add("order_directions[]", opts.Direction)

	filters := map[string]string{"kind": opts.Kind}
	if opts.TagID != "" {
		filters["tag_id"] = opts.TagID
	}
	for field, value := range opts.Filters {
		filters[field] = value
	}
	index := 0
	for _, field := range sortedKeys(filters) {
		query.Set(fmt.Sprintf("filters[%d][field]", index), field)
		query.Set(fmt.Sprintf("filters[%d][value]", index), filters[field])
		index++
	}

	var list JobList
	if err := c.do(ctx, http.MethodGet, "/jobs", query, nil, &list); err != nil {
		return nil, err
	}
	return &list, nil
}

// Job fetches one job with its full description.
func (c *Client) Job(ctx context.Context, jobID string) (json.RawMessage, error) {
	if jobID == "" {
		return nil, errors.New("job: job id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/jobs/"+jobID, nil, nil, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// JobOffers lists the bids already placed on a job.
func (c *Client) JobOffers(ctx context.Context, jobID string) (json.RawMessage, error) {
	if jobID == "" {
		return nil, errors.New("job offers: job id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/jobs/"+jobID+"/offers", nil, nil, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// MyOffers lists bids placed by the session user.
func (c *Client) MyOffers(ctx context.Context, page, pageSize int) (json.RawMessage, *Meta, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	query := url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(pageSize)}}
	var envelope struct {
		Data json.RawMessage `json:"data"`
		Meta Meta            `json:"meta"`
	}
	if err := c.do(ctx, http.MethodGet, "/me/job-freelance-offers", query, nil, &envelope); err != nil {
		return nil, nil, err
	}
	return envelope.Data, &envelope.Meta, nil
}

// MyJobs lists jobs posted by the session user.
func (c *Client) MyJobs(ctx context.Context, page, pageSize int) (json.RawMessage, *Meta, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	query := url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(pageSize)}}
	var envelope struct {
		Data json.RawMessage `json:"data"`
		Meta Meta            `json:"meta"`
	}
	if err := c.do(ctx, http.MethodGet, "/me/jobs", query, nil, &envelope); err != nil {
		return nil, nil, err
	}
	return envelope.Data, &envelope.Meta, nil
}

// Quota reports the remaining bid and job-post allowance.
type Quota struct {
	FreelanceOffers struct {
		Max     int  `json:"max_freelance_offers_count"`
		Current int  `json:"current_freelance_offers_count"`
		Reached bool `json:"reached_quota"`
	} `json:"freelance_offers_quota"`
	Jobs struct {
		Current int  `json:"current_jobs_count"`
		Max     int  `json:"max_jobs_count"`
		Reached bool `json:"reached_quota"`
	} `json:"jobs_quota"`
}

// Quota fetches the current bid and job quotas.
func (c *Client) Quota(ctx context.Context) (*Quota, error) {
	var quota Quota
	if err := c.do(ctx, http.MethodGet, "/me", nil, nil, &quota); err != nil {
		return nil, err
	}
	return &quota, nil
}

// Tags lists job categories.
func (c *Client) Tags(ctx context.Context) ([]Tag, error) {
	var envelope struct {
		Data []Tag `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/tags", nil, nil, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// BriefFile is an uploaded portfolio or brief attachment on a bid.
type BriefFile struct {
	ID   string `json:"id,omitempty"`
	URL  string `json:"url"`
	Name string `json:"name,omitempty"`
	Type string `json:"type,omitempty"`
}

// Offer is a bid on a job. Either BriefURL or at least one BriefFile is
// required, and Description must be 100 to 2000 characters.
type Offer struct {
	ProductID   string      `json:"product_id,omitempty"`
	Description string      `json:"description"`
	Budget      float64     `json:"budget"`
	WorkingDays int         `json:"working_days"`
	BriefURL    string      `json:"brief_url,omitempty"`
	BriefFiles  []BriefFile `json:"brief_files,omitempty"`
}

// Validate checks the offer against the rules the web form enforces.
func (o Offer) Validate() error {
	description := strings.TrimSpace(o.Description)
	switch {
	case len(description) < MinDescriptionChars:
		return fmt.Errorf("bid description must be at least %d characters, got %d", MinDescriptionChars, len(description))
	case len(description) > MaxDescriptionChars:
		return fmt.Errorf("bid description must be at most %d characters, got %d", MaxDescriptionChars, len(description))
	case o.Budget < 1:
		return errors.New("bid budget must be at least 1")
	case o.WorkingDays < 1:
		return errors.New("bid working_days must be at least 1")
	}
	if strings.TrimSpace(o.BriefURL) == "" && len(o.BriefFiles) == 0 {
		return errors.New("bid needs a brief_url or at least one uploaded brief file")
	}
	return nil
}

// CreateOffer places a bid on a job. This is visible to the job owner
// immediately and consumes one bid from the quota.
func (c *Client) CreateOffer(ctx context.Context, jobID string, offer Offer) (json.RawMessage, error) {
	if jobID == "" {
		return nil, errors.New("create offer: job id is required")
	}
	if err := offer.Validate(); err != nil {
		return nil, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, "/jobs/"+jobID+"/offers", nil, map[string]any{
		"job_freelance_offer": offer,
	}, &envelope); err != nil {
		return nil, err
	}
	return envelope.Data, nil
}

// DeleteOffer withdraws one of the session user's bids.
func (c *Client) DeleteOffer(ctx context.Context, offerID string) error {
	if offerID == "" {
		return errors.New("delete offer: offer id is required")
	}
	return c.do(ctx, http.MethodDelete, "/job-freelance-offers/"+offerID, nil, nil, nil)
}

// UploadBrief stores a portfolio or brief file for a bid. It posts to
// api.fastwork.id/upload/v2/jobboard/brief, not the jobboard API.
func (c *Client) UploadBrief(ctx context.Context, jobID, fileName, contentType string, data []byte) (*BriefFile, error) {
	switch {
	case jobID == "":
		return nil, errors.New("upload brief: job id is required")
	case fileName == "":
		return nil, errors.New("upload brief: file name is required")
	case len(data) == 0:
		return nil, errors.New("upload brief: file is empty")
	case len(data) > MaxBriefBytes:
		return nil, fmt.Errorf("upload brief: file is %d bytes, limit is %d", len(data), MaxBriefBytes)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	target := strings.TrimSuffix(c.cfg.UploadBase, "/") + "/upload/v2/jobboard/brief?" +
		url.Values{"file_name": {fileName}, "job_id": {jobID}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("upload brief: build request: %w", err)
	}
	token := c.tokens.AccessToken()
	if token == "" {
		return nil, errors.New("jobboard: no access token; run `fastworks login`")
	}
	req.Header.Set("authorization", "Bearer "+token)
	req.Header.Set("content-type", contentType)
	req.Header.Set("origin", c.cfg.Origin)
	if c.cfg.UserAgent != "" {
		req.Header.Set("user-agent", c.cfg.UserAgent)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upload brief: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("upload brief: read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, &APIError{StatusCode: resp.StatusCode, Op: "upload/v2/jobboard/brief", Body: string(raw)}
	}
	var envelope struct {
		Data BriefFile `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("upload brief: decode: %w", err)
	}
	if envelope.Data.URL == "" {
		return nil, fmt.Errorf("upload brief: response had no url: %s", truncate(string(raw), 200))
	}
	return &envelope.Data, nil
}

// BidSchema documents the bid payload for agents.
func BidSchema() map[string]any {
	return map[string]any{
		"endpoint": "POST jobboard-api.fastwork.id/api/jobs/{job_id}/offers {job_freelance_offer: {…}}",
		"fields": map[string]any{
			"product_id":   "one of your service ids; the job owner sees the linked service",
			"description":  fmt.Sprintf("pitch text, %d to %d characters", MinDescriptionChars, MaxDescriptionChars),
			"budget":       "your price in IDR, at least 1",
			"working_days": "delivery time in days, at least 1",
			"brief_url":    "portfolio or proposal link; required unless brief_files is set",
			"brief_files":  "uploaded attachments as [{url, id}] from upload/v2/jobboard/brief",
		},
		"workflow": []string{
			"List jobs with GET /api/jobs (filters[0][field]=kind&filters[0][value]=standard) and check already_offered.",
			"Read the job with GET /api/jobs/{id} for the full brief.",
			"Check GET /api/me for the remaining bid quota.",
			"Optional: upload attachments to api.fastwork.id/upload/v2/jobboard/brief?file_name=…&job_id=… (raw bytes).",
			"Place the bid with POST /api/jobs/{id}/offers.",
			"Track bids with GET /api/me/job-freelance-offers and withdraw with DELETE /api/job-freelance-offers/{offer_id}.",
		},
		"notes": []string{
			"Bids are limited by quota (max_freelance_offers_count in GET /api/me).",
			"A job can only be bid on once; already_offered is true afterwards.",
			"Contact information in the description is rejected by Fastwork moderation.",
		},
	}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}
