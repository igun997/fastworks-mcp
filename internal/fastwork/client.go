package fastwork

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/igun997/fastworks-mcp/internal/session"
)

// maxResponseBody caps how much of a response is buffered (8 MiB).
const maxResponseBody = 8 << 20

// Client talks to Fastwork with a persisted cookie jar and bearer token.
type Client struct {
	cfg   Config
	http  *http.Client
	jar   *session.Jar
	store *session.Store

	mu   sync.Mutex
	sess *session.Session
}

// Option customises client construction.
type Option func(*Client)

// WithHTTPClient replaces the transport, keeping the persistent cookie jar.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		if hc != nil {
			c.http = hc
		}
	}
}

// New builds a client bound to a session store. An existing session on disk is
// loaded when present; a missing session is not an error.
func New(cfg Config, store *session.Store, opts ...Option) (*Client, error) {
	if store == nil {
		return nil, errors.New("nil session store")
	}
	jar, err := session.NewJar()
	if err != nil {
		return nil, err
	}
	c := &Client{
		cfg:   cfg,
		jar:   jar,
		store: store,
		http: &http.Client{
			Timeout: cfg.Timeout,
			Jar:     jar,
			// Redirects are handled explicitly: the auth callback must not be
			// followed, otherwise Set-Cookie ordering becomes hard to inspect.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	c.http.Jar = jar

	sess, err := store.Load()
	switch {
	case err == nil:
		c.sess = sess
		c.jar.Restore(sess.Cookies)
	case errors.Is(err, session.ErrNotFound):
		c.sess = &session.Session{Profile: store.Profile()}
	default:
		return nil, err
	}
	if c.sess.DeviceID == "" {
		if id, err := session.NewDeviceID(); err == nil {
			c.sess.DeviceID = id
		}
	}
	c.seedBaseCookies()
	return c, nil
}

// Config returns the effective configuration.
func (c *Client) Config() Config { return c.cfg }

// Session returns a copy of the current session state.
func (c *Client) Session() session.Session {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.sess
}

// HasValidSession reports whether a non-expired token is available.
func (c *Client) HasValidSession() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess.Valid(time.Now())
}

// AccessToken returns the current bearer token, preferring the cookie jar.
func (c *Client) AccessToken() string {
	if v := c.jar.Value(c.cfg.SellerBase, AccessTokenCookie); v != "" {
		return v
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess.AccessToken
}

// UserID returns the session user id. Together with AccessToken this satisfies
// the chat package token source.
func (c *Client) UserID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess.UserID
}

// Persist writes the session and current cookies to disk.
func (c *Client) Persist() error {
	c.mu.Lock()
	c.sess.Cookies = c.jar.Snapshot()
	if token := c.jar.Value(c.cfg.SellerBase, AccessTokenCookie); token != "" {
		c.sess.AccessToken = token
		if claims, err := session.DecodeClaims(token); err == nil {
			c.sess.TokenExpiresAt = claims.ExpiresAt()
			if claims.UserID != "" {
				c.sess.UserID = claims.UserID
			}
		}
	}
	snapshot := *c.sess
	c.mu.Unlock()
	return c.store.Save(&snapshot)
}

// Logout clears in-memory state, cookies, and the session file.
func (c *Client) Logout() error {
	if err := c.jar.Reset(); err != nil {
		return err
	}
	c.mu.Lock()
	c.sess = &session.Session{Profile: c.store.Profile()}
	c.mu.Unlock()
	c.seedBaseCookies()
	return c.store.Clear()
}

// SaveCredentials stores login material for unattended re-authentication.
// The password is written to the session file in plain text, so this must stay
// opt-in and the file must remain owner-only (0600).
func (c *Client) SaveCredentials(email, password string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sess.Credentials = &session.Credentials{Email: email, Password: password}
}

// ForgetCredentials drops any stored password.
func (c *Client) ForgetCredentials() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sess.Credentials = nil
}

// Request describes one HTTP call.
type Request struct {
	Method string
	// URL is either absolute or a path resolved against Base.
	URL     string
	Base    string
	Query   url.Values
	Body    any
	Headers map[string]string
	// NoAuth skips the Authorization header.
	NoAuth bool
	// NoRetry skips the re-login retry on 401.
	NoRetry bool
}

// Response carries the raw result of a call.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
	URL        string
	Method     string
}

// JSON decodes the response body into out.
func (r *Response) JSON(out any) error {
	if len(r.Body) == 0 {
		return fmt.Errorf("%s %s: empty response body", r.Method, r.URL)
	}
	if err := json.Unmarshal(r.Body, out); err != nil {
		return fmt.Errorf("%s %s: decode response: %w", r.Method, r.URL, err)
	}
	return nil
}

// Do performs a request, refreshing the session once on 401 when credentials
// are available.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	resp, err := c.do(ctx, req)
	if err == nil {
		return resp, nil
	}
	if req.NoRetry || !errors.Is(err, ErrUnauthorized) || !c.canReauth() {
		return resp, err
	}
	if _, reauthErr := c.Refresh(ctx); reauthErr != nil {
		return resp, fmt.Errorf("%w (re-login failed: %v)", err, reauthErr)
	}
	req.NoRetry = true
	return c.do(ctx, req)
}

// DoJSON performs a request and decodes a JSON response into out.
func (c *Client) DoJSON(ctx context.Context, req Request, out any) (*Response, error) {
	resp, err := c.Do(ctx, req)
	if err != nil {
		return resp, err
	}
	if out == nil {
		return resp, nil
	}
	return resp, resp.JSON(out)
}

// API issues a request against the api.fastwork.id base.
func (c *Client) API(ctx context.Context, method, path string, body any, out any) (*Response, error) {
	return c.DoJSON(ctx, Request{Method: method, URL: path, Base: c.cfg.APIBase, Body: body}, out)
}

// Seller issues a request against the seller.fastwork.id base.
func (c *Client) Seller(ctx context.Context, method, path string, body any, out any) (*Response, error) {
	return c.DoJSON(ctx, Request{Method: method, URL: path, Base: c.cfg.SellerBase, Body: body}, out)
}

func (c *Client) do(ctx context.Context, req Request) (*Response, error) {
	target, err := c.resolveURL(req)
	if err != nil {
		return nil, err
	}
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}

	var reader io.Reader
	var payload []byte
	if req.Body != nil {
		switch v := req.Body.(type) {
		case []byte:
			payload = v
		case string:
			payload = []byte(v)
		case json.RawMessage:
			payload = v
		default:
			payload, err = json.Marshal(v)
			if err != nil {
				return nil, fmt.Errorf("encode request body: %w", err)
			}
		}
		reader = bytes.NewReader(payload)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	c.applyHeaders(httpReq, req, payload != nil)

	httpResp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, target, err)
	}
	defer httpResp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBody))
	if err != nil {
		return nil, fmt.Errorf("%s %s: read response: %w", method, target, err)
	}

	resp := &Response{
		StatusCode: httpResp.StatusCode,
		Header:     httpResp.Header,
		Body:       body,
		URL:        target,
		Method:     method,
	}
	if httpResp.StatusCode >= 400 {
		return resp, parseAPIError(method, target, httpResp.StatusCode, body)
	}
	return resp, nil
}

func (c *Client) resolveURL(req Request) (string, error) {
	raw := req.URL
	if raw == "" {
		return "", errors.New("empty request url")
	}
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		base := req.Base
		if base == "" {
			base = c.cfg.APIBase
		}
		raw = strings.TrimSuffix(base, "/") + "/" + strings.TrimPrefix(raw, "/")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse url %q: %w", raw, err)
	}
	if len(req.Query) > 0 {
		q := u.Query()
		for key, values := range req.Query {
			for _, value := range values {
				q.Add(key, value)
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

func (c *Client) applyHeaders(httpReq *http.Request, req Request, hasBody bool) {
	httpReq.Header.Set("accept", "application/json, text/plain, */*")
	httpReq.Header.Set("accept-language", c.cfg.Language)
	httpReq.Header.Set("user-agent", c.cfg.UserAgent)
	httpReq.Header.Set("fw-locale", c.cfg.Locale)
	if hasBody && httpReq.Header.Get("content-type") == "" {
		httpReq.Header.Set("content-type", "application/json")
	}
	httpReq.Header.Set("origin", c.cfg.SellerBase)
	httpReq.Header.Set("referer", strings.TrimSuffix(c.cfg.SellerBase, "/")+"/")

	if !req.NoAuth {
		if token := c.AccessToken(); token != "" {
			httpReq.Header.Set("authorization", "Bearer "+token)
		}
	}
	for key, value := range req.Headers {
		httpReq.Header.Set(key, value)
	}
}

func (c *Client) seedBaseCookies() {
	deviceID := c.Session().DeviceID
	cookies := []*http.Cookie{
		{Name: "lang", Value: "id", Domain: ".fastwork.id", Path: "/"},
	}
	if deviceID != "" {
		cookies = append(cookies, &http.Cookie{Name: "DEVICE_ID", Value: deviceID, Domain: ".fastwork.id", Path: "/"})
	}
	_ = c.jar.Set(c.cfg.SellerBase, cookies...)
}

func (c *Client) canReauth() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sess.Credentials != nil && c.sess.Credentials.Email != "" && c.sess.Credentials.Password != ""
}
