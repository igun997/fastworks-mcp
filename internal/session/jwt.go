package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Claims holds the subset of JWT payload fields Fastwork issues.
type Claims struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"`
	Issuer string `json:"iss"`
	Sub    string `json:"sub"`
	Exp    int64  `json:"exp"`
}

// ErrInvalidToken reports a token that cannot be decoded.
var ErrInvalidToken = errors.New("invalid jwt")

// ExpiresAt returns token expiry as time, zero when absent.
func (c Claims) ExpiresAt() time.Time {
	if c.Exp == 0 {
		return time.Time{}
	}
	return time.Unix(c.Exp, 0).UTC()
}

// DecodeClaims reads JWT claims without verifying the signature. The token is
// issued and validated by Fastwork; the CLI only needs expiry and identity.
func DecodeClaims(token string) (Claims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Claims{}, fmt.Errorf("%w: expected 3 segments, got %d", ErrInvalidToken, len(parts))
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return Claims{}, fmt.Errorf("%w: payload: %v", ErrInvalidToken, err)
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Claims{}, fmt.Errorf("%w: payload json: %v", ErrInvalidToken, err)
	}
	return claims, nil
}
