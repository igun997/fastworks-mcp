package fastwork

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// User is the seller profile returned by POST /api/user.
type User struct {
	ID                       string  `json:"id"`
	AccountStatus            string  `json:"account_status"`
	FirstName                string  `json:"first_name"`
	LastName                 string  `json:"last_name"`
	DisplayName              string  `json:"display_name"`
	Email                    string  `json:"email"`
	Image                    string  `json:"image"`
	Username                 string  `json:"username"`
	IsSelling                bool    `json:"is_selling"`
	PhoneNumber              string  `json:"phone_number"`
	BannedAt                 *string `json:"banned_at"`
	SellerVerificationStatus int     `json:"seller_verification_status"`
	NationalCard             *struct {
		Status string `json:"status"`
		UserID string `json:"user_id"`
	} `json:"national_card"`
}

type userEnvelope struct {
	User        *User  `json:"user"`
	IsLoggedIn  bool   `json:"isLoggedIn"`
	AccessToken string `json:"accessToken"`
}

// CurrentUser validates the session against the seller app and returns the
// profile. It doubles as the session health check.
func (c *Client) CurrentUser(ctx context.Context) (*User, error) {
	token := c.AccessToken()
	if token == "" {
		return nil, ErrNoSession
	}

	var envelope userEnvelope
	_, err := c.DoJSON(ctx, Request{
		Method:  http.MethodPost,
		URL:     "/api/user",
		Base:    c.cfg.SellerBase,
		Body:    map[string]string{"accessToken": token},
		NoRetry: true,
	}, &envelope)
	if err != nil {
		return nil, fmt.Errorf("current user: %w", err)
	}
	if !envelope.IsLoggedIn || envelope.User == nil {
		return nil, fmt.Errorf("current user: %w", ErrUnauthorized)
	}

	c.mu.Lock()
	c.sess.UserID = envelope.User.ID
	c.sess.Email = envelope.User.Email
	c.sess.Username = envelope.User.Username
	c.sess.DisplayName = envelope.User.DisplayName
	c.mu.Unlock()

	if envelope.AccessToken != "" && envelope.AccessToken != token {
		if err := c.jar.Set(c.cfg.SellerBase, &http.Cookie{
			Name:   AccessTokenCookie,
			Value:  envelope.AccessToken,
			Domain: ".fastwork.id",
			Path:   "/",
		}); err != nil {
			return envelope.User, fmt.Errorf("store rotated token: %w", err)
		}
	}
	return envelope.User, nil
}

// EnsureSession guarantees a usable token, refreshing with stored credentials
// when the token is missing or expired.
func (c *Client) EnsureSession(ctx context.Context) (*User, error) {
	if c.HasValidSession() {
		user, err := c.CurrentUser(ctx)
		if err == nil {
			return user, nil
		}
		if !errors.Is(err, ErrUnauthorized) {
			return nil, err
		}
	}
	if !c.canReauth() {
		return nil, ErrNoSession
	}
	return c.Refresh(ctx)
}
