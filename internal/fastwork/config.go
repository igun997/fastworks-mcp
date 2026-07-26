package fastwork

import (
	"os"
	"time"
)

// Default endpoint and client values captured from the seller web app.
const (
	DefaultAPIBase     = "https://api.fastwork.id"
	DefaultSellerBase  = "https://seller.fastwork.id"
	DefaultAuthBase    = "https://auth2.fastwork.id"
	DefaultClientID    = "d4ae0ce7-bfc5-47fa-98f5-e23b36db9501"
	DefaultCallbackURL = "https://seller.fastwork.id/callback?redirect=Lw%3D%3D"
	DefaultUserAgent   = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36"
	DefaultLanguage    = "id,en-US;q=0.9,en;q=0.8"
	DefaultLocale      = "id-ID"
	DefaultChatBase    = "https://chat-api.fastwork.id"
	AccessTokenCookie  = "accessToken"
)

// Config controls endpoints and request identity.
type Config struct {
	APIBase     string
	SellerBase  string
	AuthBase    string
	ChatBase    string
	ClientID    string
	CallbackURL string
	UserAgent   string
	Language    string
	Locale      string
	Timeout     time.Duration
}

// DefaultConfig returns defaults, overridable through environment variables.
func DefaultConfig() Config {
	cfg := Config{
		APIBase:     envOr("FASTWORK_API_BASE", DefaultAPIBase),
		SellerBase:  envOr("FASTWORK_SELLER_BASE", DefaultSellerBase),
		AuthBase:    envOr("FASTWORK_AUTH_BASE", DefaultAuthBase),
		ChatBase:    envOr("FASTWORK_CHAT_BASE", DefaultChatBase),
		ClientID:    envOr("FASTWORK_CLIENT_ID", DefaultClientID),
		CallbackURL: envOr("FASTWORK_CALLBACK_URL", DefaultCallbackURL),
		UserAgent:   envOr("FASTWORK_USER_AGENT", DefaultUserAgent),
		Language:    envOr("FASTWORK_LANGUAGE", DefaultLanguage),
		Locale:      envOr("FASTWORK_LOCALE", DefaultLocale),
		Timeout:     30 * time.Second,
	}
	if raw := os.Getenv("FASTWORK_TIMEOUT"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			cfg.Timeout = d
		}
	}
	return cfg
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
