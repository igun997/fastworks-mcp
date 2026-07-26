package session

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testToken(t *testing.T, exp int64) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(Claims{UserID: "user-1", Issuer: "fastwork", Sub: "user-1", Exp: exp})
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

func TestDecodeClaims(t *testing.T) {
	exp := time.Now().Add(time.Hour).Unix()
	claims, err := DecodeClaims(testToken(t, exp))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if claims.UserID != "user-1" {
		t.Fatalf("user id = %q, want user-1", claims.UserID)
	}
	if got := claims.ExpiresAt().Unix(); got != exp {
		t.Fatalf("exp = %d, want %d", got, exp)
	}
	if _, err := DecodeClaims("not-a-jwt"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v, want ErrInvalidToken", err)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "config", "fastworks")
	t.Setenv("FASTWORKS_SESSION_DIR", dir)

	store, err := NewStore("")
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if store.Profile() != DefaultProfile {
		t.Fatalf("profile = %q", store.Profile())
	}
	if _, err := store.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("load err = %v, want ErrNotFound", err)
	}

	want := &Session{
		AccessToken:    testToken(t, time.Now().Add(time.Hour).Unix()),
		TokenExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second),
		UserID:         "user-1",
		Email:          "seller@example.com",
		DeviceID:       "device-1",
		Cookies: []Cookie{{
			Name:   "accessToken",
			Value:  "token",
			Domain: ".example.com",
			Path:   "/",
			Origin: "https://seller.example.com",
		}},
	}
	if err := store.Save(want); err != nil {
		t.Fatalf("save: %v", err)
	}

	info, err := os.Stat(store.Path())
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("file mode = %o, want 600", mode)
	}
	if dirInfo, err := os.Stat(filepath.Dir(store.Path())); err != nil {
		t.Fatalf("stat dir: %v", err)
	} else if mode := dirInfo.Mode().Perm(); mode != 0o700 {
		t.Fatalf("dir mode = %o, want 700", mode)
	}

	got, err := store.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if got.UserID != want.UserID || got.Email != want.Email || len(got.Cookies) != 1 {
		t.Fatalf("loaded session mismatch: %+v", got)
	}
	if !got.Valid(time.Now()) {
		t.Fatal("session should be valid")
	}
	if got.Valid(time.Now().Add(2 * time.Hour)) {
		t.Fatal("session should be expired in the future")
	}

	if err := store.Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if _, err := store.Load(); !errors.Is(err, ErrNotFound) {
		t.Fatalf("load after clear = %v, want ErrNotFound", err)
	}
	if err := store.Clear(); err != nil {
		t.Fatalf("clear twice: %v", err)
	}
}

func TestStoreRejectsBadProfile(t *testing.T) {
	if _, err := NewStore("../escape"); err == nil {
		t.Fatal("expected error for traversal profile")
	}
}

func TestJarPersistence(t *testing.T) {
	jar, err := NewJar()
	if err != nil {
		t.Fatalf("new jar: %v", err)
	}
	if err := jar.Set("https://seller.example.com/", &http.Cookie{
		Name:    "accessToken",
		Value:   "abc123",
		Domain:  ".example.com",
		Path:    "/",
		Expires: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got := jar.Value("https://seller.example.com/", "accessToken"); got != "abc123" {
		t.Fatalf("value = %q", got)
	}

	snapshot := jar.Snapshot()
	if len(snapshot) != 1 {
		t.Fatalf("snapshot len = %d", len(snapshot))
	}

	restored, err := NewJar()
	if err != nil {
		t.Fatalf("new jar: %v", err)
	}
	restored.Restore(snapshot)
	if got := restored.Value("https://api.example.com/", "accessToken"); got != "abc123" {
		t.Fatalf("restored cross-subdomain value = %q, want abc123", got)
	}

	if err := restored.Reset(); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if got := restored.Value("https://seller.example.com/", "accessToken"); got != "" {
		t.Fatalf("value after reset = %q", got)
	}
}

func TestJarDropsExpiredCookies(t *testing.T) {
	jar, err := NewJar()
	if err != nil {
		t.Fatalf("new jar: %v", err)
	}
	jar.Restore([]Cookie{{
		Name:    "stale",
		Value:   "x",
		Domain:  ".example.com",
		Path:    "/",
		Origin:  "https://seller.example.com",
		Expires: time.Now().Add(-time.Hour),
	}})
	if len(jar.Snapshot()) != 0 {
		t.Fatal("expired cookie should not be restored")
	}
}

func TestNewDeviceID(t *testing.T) {
	id, err := NewDeviceID()
	if err != nil {
		t.Fatalf("device id: %v", err)
	}
	if len(id) != 36 || id[14] != '4' {
		t.Fatalf("device id = %q, want uuid v4", id)
	}
}
