package fastwork

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/igun997/fastworks-mcp/internal/session"
)

// AuthorizationCode is the short-lived code returned by POST /auth/v2/login.
type AuthorizationCode struct {
	ID                string `json:"id"`
	AuthorizationCode string `json:"authorization_code"`
	ClientID          string `json:"client_id"`
	UserID            string `json:"user_id"`
	CallbackURL       string `json:"callback_url"`
	ExpiredAt         int64  `json:"expired_at"`
	IsUsed            bool   `json:"is_used"`
}

type loginEnvelope struct {
	Data AuthorizationCode `json:"data"`
}

// Login performs the full auth chain:
//  1. POST {api}/auth/v2/login          -> authorization_code
//  2. GET  {seller}/callback?code=...   -> Set-Cookie accessToken
//  3. POST {seller}/api/user            -> profile + session confirmation
//
// The resulting session is persisted before returning.
func (c *Client) Login(ctx context.Context, email, password string) (*User, error) {
	if email == "" || password == "" {
		return nil, errors.New("email and password are required")
	}

	code, err := c.authorizationCode(ctx, email, password)
	if err != nil {
		return nil, err
	}
	if err := c.exchangeCode(ctx, code.AuthorizationCode); err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.sess.Email = email
	if code.UserID != "" {
		c.sess.UserID = code.UserID
	}
	c.mu.Unlock()

	user, err := c.CurrentUser(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.Persist(); err != nil {
		return user, fmt.Errorf("save session: %w", err)
	}
	return user, nil
}

// Refresh re-runs the login chain with stored credentials.
func (c *Client) Refresh(ctx context.Context) (*User, error) {
	c.mu.Lock()
	creds := c.sess.Credentials
	c.mu.Unlock()
	if creds == nil || creds.Email == "" || creds.Password == "" {
		return nil, errors.New("no stored credentials: run `fastworks login --save-credentials` to enable refresh")
	}
	return c.Login(ctx, creds.Email, creds.Password)
}

func (c *Client) authorizationCode(ctx context.Context, email, password string) (*AuthorizationCode, error) {
	payload := map[string]string{
		"callback_url": c.cfg.CallbackURL,
		"client_id":    c.cfg.ClientID,
		"auth_user":    email,
		"password":     password,
	}
	var envelope loginEnvelope
	_, err := c.DoJSON(ctx, Request{
		Method:  http.MethodPost,
		URL:     "/auth/v2/login",
		Base:    c.cfg.APIBase,
		Body:    payload,
		NoAuth:  true,
		NoRetry: true,
		Headers: map[string]string{
			"origin":  c.cfg.AuthBase,
			"referer": c.cfg.AuthBase + "/",
		},
	}, &envelope)
	if err != nil {
		return nil, fmt.Errorf("login: %w", err)
	}
	if envelope.Data.AuthorizationCode == "" {
		return nil, errors.New("login: response contained no authorization_code")
	}
	return &envelope.Data, nil
}

func (c *Client) exchangeCode(ctx context.Context, code string) error {
	callback, err := url.Parse(c.cfg.CallbackURL)
	if err != nil {
		return fmt.Errorf("parse callback url: %w", err)
	}
	q := callback.Query()
	q.Set("code", code)
	callback.RawQuery = q.Encode()

	resp, err := c.Do(ctx, Request{
		Method:  http.MethodGet,
		URL:     callback.String(),
		NoAuth:  true,
		NoRetry: true,
	})
	if err != nil {
		return fmt.Errorf("callback exchange: %w", err)
	}
	if resp.StatusCode != http.StatusOK && (resp.StatusCode < 300 || resp.StatusCode > 399) {
		return fmt.Errorf("callback exchange: unexpected status %d", resp.StatusCode)
	}

	token := c.jar.Value(c.cfg.SellerBase, AccessTokenCookie)
	if token == "" {
		return errors.New("callback exchange: no accessToken cookie returned")
	}
	claims, err := session.DecodeClaims(token)
	if err != nil {
		return fmt.Errorf("callback exchange: %w", err)
	}
	if exp := claims.ExpiresAt(); !exp.IsZero() && exp.Before(time.Now()) {
		return fmt.Errorf("callback exchange: token already expired at %s", exp.Format(time.RFC3339))
	}

	c.mu.Lock()
	c.sess.AccessToken = token
	c.sess.TokenExpiresAt = claims.ExpiresAt()
	if claims.UserID != "" {
		c.sess.UserID = claims.UserID
	}
	c.mu.Unlock()
	return nil
}
