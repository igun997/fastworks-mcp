package fastwork

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/igun997/fastworks-mcp/internal/session"
)

func jwtFor(t *testing.T, userID string, exp time.Time) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(map[string]any{"user_id": userID, "sub": userID, "iss": "fastwork", "exp": exp.Unix()})
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

// fakeFastwork mimics the login chain and a couple of seller endpoints.
type fakeFastwork struct {
	server     *httptest.Server
	token      string
	logins     atomic.Int32
	orderCalls atomic.Int32
	// failFirstOrderCall makes the first my-orders request answer 401 so the
	// retry-after-refresh path is exercised.
	failFirstOrderCall bool
}

func newFakeFastwork(t *testing.T) *fakeFastwork {
	t.Helper()
	fake := &fakeFastwork{token: jwtFor(t, "user-1", time.Now().Add(time.Hour))}

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/v2/login", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AuthUser string `json:"auth_user"`
			Password string `json:"password"`
			ClientID string `json:"client_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if body.AuthUser != "seller@example.com" || body.Password != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"error_code":"unauthorized","status":401,"message":"Unauthorized"}}`))
			return
		}
		fake.logins.Add(1)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"authorization_code":"code-1","client_id":"` + body.ClientID + `","user_id":"user-1"}}`))
	})
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("code") != "code-1" {
			http.Error(w, "bad code", http.StatusBadRequest)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: AccessTokenCookie, Value: fake.token, Path: "/"})
		w.Header().Set("location", "/")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/api/user", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AccessToken string `json:"accessToken"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.AccessToken == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"isLoggedIn":false}`))
			return
		}
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"user":{"id":"user-1","email":"seller@example.com","username":"seller","display_name":"Seller","is_selling":true},"isLoggedIn":true,"accessToken":"` + body.AccessToken + `"}`))
	})
	mux.HandleFunc("/api/v4/user/user-1/my-orders", func(w http.ResponseWriter, r *http.Request) {
		if fake.orderCalls.Add(1) == 1 && fake.failFirstOrderCall {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"error_code":"unauthorized","status":401,"message":"Unauthorized"}}`))
			return
		}
		if got := r.Header.Get("authorization"); !strings.HasPrefix(got, "Bearer ") {
			http.Error(w, "missing bearer", http.StatusUnauthorized)
			return
		}
		var body struct {
			Page     int `json:"page"`
			PageSize int `json:"page_size"`
			Status   int `json:"status"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"order-1","status":` + itoa(body.Status) + `}],"metadata":{"page":` + itoa(body.Page) + `,"page_size":` + itoa(body.PageSize) + `,"total_items":1,"total_pages":1}}`))
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("content-type", "application/json")
		if strings.Contains(body.Query, "boom") {
			_, _ = w.Write([]byte(`{"data":null,"errors":[{"message":"nope"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"user":{"credits":"1000","pending_withdrawal_credits":"0","bank_accounts":[{"bank_name":"BCA","bank_full_name":"Bank Central Asia","status":"APPROVED"}]}}}`))
	})
	mux.HandleFunc("/api/v4/user/user-1/online-stats", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "want PUT", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	fake.server = httptest.NewServer(mux)
	t.Cleanup(fake.server.Close)
	return fake
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

func (f *fakeFastwork) config() Config {
	cfg := DefaultConfig()
	cfg.APIBase = f.server.URL
	cfg.SellerBase = f.server.URL
	cfg.AuthBase = f.server.URL
	cfg.CallbackURL = f.server.URL + "/callback?redirect=Lw%3D%3D"
	cfg.Timeout = 5 * time.Second
	return cfg
}

func newTestClient(t *testing.T, fake *fakeFastwork) *Client {
	t.Helper()
	t.Setenv("FASTWORKS_SESSION_DIR", t.TempDir())
	store, err := session.NewStore("test")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	client, err := New(fake.config(), store)
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	return client
}

func TestLoginPersistsSession(t *testing.T) {
	fake := newFakeFastwork(t)
	client := newTestClient(t, fake)

	user, err := client.Login(context.Background(), "seller@example.com", "secret")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if user.Username != "seller" {
		t.Fatalf("username = %q", user.Username)
	}
	if !client.HasValidSession() {
		t.Fatal("session should be valid after login")
	}
	if client.UserID() != "user-1" {
		t.Fatalf("user id = %q", client.UserID())
	}

	sess := client.Session()
	if sess.AccessToken != fake.token {
		t.Fatal("token not stored")
	}
	if sess.TokenExpiresAt.IsZero() {
		t.Fatal("token expiry not parsed")
	}

	// A fresh client on the same profile must reuse the stored cookies.
	store, err := session.NewStore("test")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	reloaded, err := New(fake.config(), store)
	if err != nil {
		t.Fatalf("reload client: %v", err)
	}
	if reloaded.AccessToken() != fake.token {
		t.Fatal("token not restored from disk")
	}
}

func TestLoginRejectsBadCredentials(t *testing.T) {
	fake := newFakeFastwork(t)
	client := newTestClient(t, fake)

	_, err := client.Login(context.Background(), "seller@example.com", "wrong")
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
}

func TestMyOrdersRetriesAfterUnauthorized(t *testing.T) {
	fake := newFakeFastwork(t)
	fake.failFirstOrderCall = true
	client := newTestClient(t, fake)

	if _, err := client.Login(context.Background(), "seller@example.com", "secret"); err != nil {
		t.Fatalf("login: %v", err)
	}
	client.SaveCredentials("seller@example.com", "secret")

	list, err := client.MyOrders(context.Background(), "", OrderListOptions{Page: 2, PageSize: 5})
	if err != nil {
		t.Fatalf("my orders: %v", err)
	}
	if list.Metadata.Page != 2 || list.Metadata.PageSize != 5 {
		t.Fatalf("metadata = %+v", list.Metadata)
	}
	if len(list.Data) != 1 {
		t.Fatalf("orders = %d", len(list.Data))
	}
	if fake.logins.Load() != 2 {
		t.Fatalf("logins = %d, want 2 (initial + refresh)", fake.logins.Load())
	}
}

func TestMyOrdersWithoutCredentialsDoesNotRetry(t *testing.T) {
	fake := newFakeFastwork(t)
	fake.failFirstOrderCall = true
	client := newTestClient(t, fake)

	if _, err := client.Login(context.Background(), "seller@example.com", "secret"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := client.MyOrders(context.Background(), "", OrderListOptions{}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("err = %v, want ErrUnauthorized", err)
	}
	if fake.logins.Load() != 1 {
		t.Fatalf("logins = %d, want 1", fake.logins.Load())
	}
}

func TestParseOrderStatus(t *testing.T) {
	cases := map[string]OrderStatus{
		"":                     OrderStatusSelling,
		"selling":              OrderStatusSelling,
		"approval":             OrderStatusWaitingForApproval,
		"waiting-for-approval": OrderStatusWaitingForApproval,
		"7":                    OrderStatus(7),
	}
	for input, want := range cases {
		got, err := ParseOrderStatus(input)
		if err != nil {
			t.Fatalf("parse %q: %v", input, err)
		}
		if got != want {
			t.Fatalf("parse %q = %d, want %d", input, got, want)
		}
	}
	if _, err := ParseOrderStatus("nonsense"); err == nil {
		t.Fatal("expected error for unknown status")
	}
}

func TestGraphQLErrorsSurface(t *testing.T) {
	fake := newFakeFastwork(t)
	client := newTestClient(t, fake)
	if _, err := client.Login(context.Background(), "seller@example.com", "secret"); err != nil {
		t.Fatalf("login: %v", err)
	}

	wallet, err := client.Wallet(context.Background())
	if err != nil {
		t.Fatalf("wallet: %v", err)
	}
	if wallet.Credits != "1000" || len(wallet.BankAccounts) != 1 {
		t.Fatalf("wallet = %+v", wallet)
	}

	_, err = client.GraphQL(context.Background(), "query { boom }", nil, nil)
	var gqlErr GraphQLErrors
	if !errors.As(err, &gqlErr) {
		t.Fatalf("err = %v, want GraphQLErrors", err)
	}
	if len(gqlErr) != 1 || gqlErr[0].Message != "nope" {
		t.Fatalf("graphql errors = %+v", gqlErr)
	}
}

func TestPresenceUsesPut(t *testing.T) {
	fake := newFakeFastwork(t)
	client := newTestClient(t, fake)
	if _, err := client.Login(context.Background(), "seller@example.com", "secret"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if err := client.Presence(context.Background(), ""); err != nil {
		t.Fatalf("presence: %v", err)
	}
}

func TestLogoutClearsState(t *testing.T) {
	fake := newFakeFastwork(t)
	client := newTestClient(t, fake)
	if _, err := client.Login(context.Background(), "seller@example.com", "secret"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if err := client.Logout(); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if client.AccessToken() != "" {
		t.Fatal("token should be cleared")
	}
	if _, err := client.CurrentUser(context.Background()); !errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want ErrNoSession", err)
	}
}
