package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/igun997/fastworks-mcp/internal/chat"
	"github.com/igun997/fastworks-mcp/internal/session"
)

func jwtFor(t *testing.T, userID string, exp time.Time) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(map[string]any{"user_id": userID, "sub": userID, "iss": "fastwork", "exp": exp.Unix()})
	if err != nil {
		t.Fatalf("claims: %v", err)
	}
	return header + "." + base64.RawURLEncoding.EncodeToString(payload) + ".sig"
}

// seedSession writes a ready-to-use session so the server starts authenticated.
func seedSession(t *testing.T, apiBase string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FASTWORKS_SESSION_DIR", dir)
	t.Setenv("FASTWORK_API_BASE", apiBase)
	t.Setenv("FASTWORK_SELLER_BASE", apiBase)
	t.Setenv("FASTWORK_AUTH_BASE", apiBase)
	t.Setenv("FASTWORK_CALLBACK_URL", apiBase+"/callback?redirect=Lw%3D%3D")
	t.Setenv("FASTWORK_CHAT_API_BASE", apiBase+"/chat/api")
	t.Setenv("FASTWORK_CHAT_BFF_BASE", apiBase+"/chatbff/api")

	store, err := session.NewStore("test")
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	token := jwtFor(t, "user-1", time.Now().Add(time.Hour))
	sess := &session.Session{
		AccessToken:    token,
		TokenExpiresAt: time.Now().Add(time.Hour).UTC(),
		UserID:         "user-1",
		Email:          "seller@example.com",
		Username:       "seller",
		Cookies: []session.Cookie{{
			Name:   "accessToken",
			Value:  token,
			Path:   "/",
			Origin: apiBase,
		}},
	}
	if err := store.Save(sess); err != nil {
		t.Fatalf("save session: %v", err)
	}
	return token
}

func fakeBackend(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/user", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"user":{"id":"user-1","email":"seller@example.com","username":"seller","display_name":"Seller"},"isLoggedIn":true}`))
	})
	mux.HandleFunc("/api/v4/user/user-1/my-orders", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"order-1"}],"metadata":{"page":1,"page_size":10,"total_items":1,"total_pages":1}}`))
	})
	mux.HandleFunc("/api/v4/product.getMyServices", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"main":{"id":"svc-1","title":"Build an app","status":4,"show":true}}]}`))
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"user":{"credits":"2500","pending_withdrawal_credits":"0","bank_accounts":[]}}}`))
	})
	mux.HandleFunc("/chat/api/rooms.list", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"room-1","reference_code":"ref1","unread_messages_count":3},{"id":"room-2","unread_messages_count":0}]}`))
	})
	mux.HandleFunc("/chat/api/rooms.markAsRead", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	mux.HandleFunc("/v1/products.create", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"product_id":"draft-1"}}`))
	})
	mux.HandleFunc("/v1/products.getBasic", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"draft-1","title":"Draft"}}`))
	})
	mux.HandleFunc("/v1/products.update", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"data":{"success":true,"echo":` + string(body) + `}}`))
	})
	mux.HandleFunc("/upload/v2/product", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"url":"https://cdn/img.png","thumbnail_url":"https://cdn/thumb.png"}}`))
	})
	mux.HandleFunc("/api/product/draft-1/remove", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	// chat web app backend (BFF)
	mux.HandleFunc("/chatbff/api/v1/orders.getForChat", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"order_code":"SOD105EI","status":9,"role":"seller"},"ok":true}`))
	})
	mux.HandleFunc("/chatbff/api/v1/orders.listSubmitWorks", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[],"ok":true}`))
	})
	mux.HandleFunc("/chatbff/api/upload/upload.chatFile", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"id":"f1","file_url":"https://signed","file_object_key":"chats/room-1/files/a.txt"},"ok":true}`))
	})
	mux.HandleFunc("/chatbff/api/v1/orders.submitWork", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"data":{"echo":` + string(body) + `},"ok":true}`))
	})
	mux.HandleFunc("/chatbff/api/order/order.createQuotation", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"data":{"echo":` + string(body) + `},"ok":true}`))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// exchange runs one request/response round trip against a server instance.
func exchange(t *testing.T, requests ...string) []map[string]any {
	t.Helper()
	backend := fakeBackend(t)
	seedSession(t, backend.URL)

	input := strings.NewReader(strings.Join(requests, "\n") + "\n")
	var out bytes.Buffer
	server, err := New(input, &out, Options{Profile: "test", Version: "test"})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	if err := server.Serve(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}

	var responses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		responses = append(responses, msg)
	}
	return responses
}

func toolText(t *testing.T, resp map[string]any) string {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result in %v", resp)
	}
	content, ok := result["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("no content in %v", result)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	if isErr, _ := result["isError"].(bool); isErr {
		t.Fatalf("tool returned error: %s", text)
	}
	return text
}

func TestInitializeAndToolsList(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	)
	if len(responses) != 2 {
		t.Fatalf("responses = %d, want 2 (notification has no reply)", len(responses))
	}

	initResult := responses[0]["result"].(map[string]any)
	if initResult["protocolVersion"] != protocolVersion {
		t.Fatalf("protocol = %v", initResult["protocolVersion"])
	}
	serverInfo := initResult["serverInfo"].(map[string]any)
	if serverInfo["name"] != "fastworks-mcp" {
		t.Fatalf("server name = %v", serverInfo["name"])
	}

	toolsResult := responses[1]["result"].(map[string]any)
	list := toolsResult["tools"].([]any)
	if len(list) < 15 {
		t.Fatalf("tools = %d, want at least 15", len(list))
	}
	names := map[string]bool{}
	for _, item := range list {
		tool := item.(map[string]any)
		names[tool["name"].(string)] = true
		if _, ok := tool["inputSchema"].(map[string]any); !ok {
			t.Fatalf("tool %v missing inputSchema", tool["name"])
		}
	}
	for _, want := range []string{
		"fastwork_whoami", "fastwork_orders_list", "fastwork_services_list",
		"fastwork_wallet", "fastwork_withdrawals_list", "fastwork_seller_stats",
		"fastwork_chat_rooms", "fastwork_chat_send", "fastwork_chat_events",
		"fastwork_presence_ping", "fastwork_api_call",
	} {
		if !names[want] {
			t.Fatalf("missing tool %s", want)
		}
	}
}

func TestToolCallOrdersAndWallet(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_orders_list","arguments":{"status":"selling","limit":10}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fastwork_wallet","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fastwork_services_list","arguments":{}}}`,
	)
	if len(responses) != 3 {
		t.Fatalf("responses = %d", len(responses))
	}
	if got := toolText(t, responses[0]); !strings.Contains(got, "order-1") {
		t.Fatalf("orders text = %s", got)
	}
	if got := toolText(t, responses[1]); !strings.Contains(got, "2500") {
		t.Fatalf("wallet text = %s", got)
	}
	if got := toolText(t, responses[2]); !strings.Contains(got, "svc-1") {
		t.Fatalf("services text = %s", got)
	}
}

func TestChatRoomsUnreadFilter(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_chat_rooms","arguments":{"unread_only":true}}}`,
	)
	text := toolText(t, responses[0])
	if !strings.Contains(text, "room-1") || strings.Contains(text, "room-2") {
		t.Fatalf("unread filter failed: %s", text)
	}
}

func TestUnknownToolIsMethodNotFound(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"nope","arguments":{}}}`,
	)
	errObj, ok := responses[0]["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error, got %v", responses[0])
	}
	if int(errObj["code"].(float64)) != codeMethodNotFound {
		t.Fatalf("code = %v", errObj["code"])
	}
}

func TestChatEventsWithoutRealtimeReportsToolError(t *testing.T) {
	backend := fakeBackend(t)
	seedSession(t, backend.URL)

	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_chat_events","arguments":{}}}` + "\n")
	var out bytes.Buffer
	server, err := New(input, &out, Options{Profile: "test"})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	if err := server.Serve(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	result := resp["result"].(map[string]any)
	if isErr, _ := result["isError"].(bool); !isErr {
		t.Fatalf("expected tool error, got %v", result)
	}
}

func TestDrainEventsFilterAndLimit(t *testing.T) {
	s := &Server{}
	s.events = []chat.Event{
		{Event: chat.EventNewMessage},
		{Event: chat.EventOrderUpdated},
		{Event: chat.EventNewMessage},
	}

	got := s.drainEvents(map[string]bool{chat.EventNewMessage: true}, 1)
	if len(got) != 1 || got[0].Event != chat.EventNewMessage {
		t.Fatalf("drained = %+v", got)
	}
	// One new_message plus the filtered-out order event stay buffered.
	if len(s.events) != 2 {
		t.Fatalf("remaining = %+v", s.events)
	}

	rest := s.drainEvents(nil, 0)
	if len(rest) != 2 {
		t.Fatalf("rest = %+v", rest)
	}
	if len(s.events) != 0 {
		t.Fatalf("buffer should be empty, got %+v", s.events)
	}
}

func TestArgHelpers(t *testing.T) {
	args := map[string]any{
		"str":   "  value  ",
		"num":   float64(7),
		"numS":  "12",
		"boolT": true,
		"boolS": "true",
		"list":  []any{"a", "b"},
		"csv":   "c,d",
	}
	if argString(args, "str") != "value" {
		t.Fatal("argString should trim")
	}
	if argInt(args, "num", 0) != 7 || argInt(args, "numS", 0) != 12 || argInt(args, "missing", 3) != 3 {
		t.Fatal("argInt mismatch")
	}
	if !argBool(args, "boolT") || !argBool(args, "boolS") || argBool(args, "missing") {
		t.Fatal("argBool mismatch")
	}
	if got := argStrings(args, "list"); len(got) != 2 || got[0] != "a" {
		t.Fatalf("argStrings list = %v", got)
	}
	if got := argStrings(args, "csv"); len(got) != 2 || got[1] != "d" {
		t.Fatalf("argStrings csv = %v", got)
	}
}

func TestServiceToolsCoverCRUD(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_service_create_draft","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fastwork_service_get","arguments":{"product_id":"draft-1","section":"basic"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fastwork_service_update","arguments":{"product_id":"draft-1","patch":{"title":"Renamed"}}}}`,
	)
	if got := toolText(t, responses[0]); !strings.Contains(got, "draft-1") {
		t.Fatalf("create text = %s", got)
	}
	if got := toolText(t, responses[1]); !strings.Contains(got, "Draft") {
		t.Fatalf("get text = %s", got)
	}
	updated := toolText(t, responses[2])
	if !strings.Contains(updated, "Renamed") || !strings.Contains(updated, "product_id") {
		t.Fatalf("update echo = %s", updated)
	}
}

func TestServiceDeleteRequiresConfirm(t *testing.T) {
	backend := fakeBackend(t)
	seedSession(t, backend.URL)

	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_service_delete","arguments":{"product_id":"draft-1"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fastwork_service_delete","arguments":{"product_id":"draft-1","confirm":true}}}` + "\n")
	var out bytes.Buffer
	server, err := New(input, &out, Options{Profile: "test"})
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	if err := server.Serve(context.Background()); err != nil {
		t.Fatalf("serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("responses = %d", len(lines))
	}
	var refused map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &refused); err != nil {
		t.Fatalf("decode: %v", err)
	}
	result := refused["result"].(map[string]any)
	if isErr, _ := result["isError"].(bool); !isErr {
		t.Fatalf("delete without confirm should fail: %v", result)
	}

	var confirmed map[string]any
	if err := json.Unmarshal([]byte(lines[1]), &confirmed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got := toolText(t, confirmed); !strings.Contains(got, `"removed": true`) {
		t.Fatalf("confirmed delete = %s", got)
	}
}

func TestServiceUploadMediaFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cover.png")
	if err := os.WriteFile(path, []byte{0x89, 'P', 'N', 'G'}, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name":      "fastwork_service_upload_media",
			"arguments": map[string]any{"product_id": "draft-1", "file_path": path},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	responses := exchange(t, string(payload))
	if got := toolText(t, responses[0]); !strings.Contains(got, "thumbnail_url") {
		t.Fatalf("upload text = %s", got)
	}
}

func TestServiceUploadMediaFromBase64(t *testing.T) {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "fastwork_service_upload_media",
			"arguments": map[string]any{
				"product_id":     "draft-1",
				"file_name":      "cover.png",
				"content_base64": base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'}),
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	responses := exchange(t, string(payload))
	if got := toolText(t, responses[0]); !strings.Contains(got, "https://cdn/img.png") {
		t.Fatalf("upload text = %s", got)
	}
}

func TestServiceSchemaToolListsFields(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_service_schema","arguments":{}}}`,
	)
	text := toolText(t, responses[0])
	for _, want := range []string{"product_id", "base_price", "package_type", "images", "workflow", "limits"} {
		if !strings.Contains(text, want) {
			t.Fatalf("schema text missing %q: %s", want, text)
		}
	}
}

func TestOrderAndQuotationTools(t *testing.T) {
	responses := exchange(t,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"fastwork_order_get","arguments":{"order_code":"SOD105EI"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"fastwork_order_works","arguments":{"order_id":"order-1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fastwork_order_submit_work","arguments":{"order_code":"SOD105EI","links":["https://drive.example/progress"]}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"fastwork_quotation_schema","arguments":{}}}`,
	)
	if got := toolText(t, responses[0]); !strings.Contains(got, "SOD105EI") {
		t.Fatalf("order get = %s", got)
	}
	if got := toolText(t, responses[1]); !strings.Contains(got, "[]") {
		t.Fatalf("order works = %s", got)
	}
	submitted := toolText(t, responses[2])
	if !strings.Contains(submitted, "drive.example") || !strings.Contains(submitted, `"submitted": 1`) {
		t.Fatalf("submit work = %s", submitted)
	}
	if got := toolText(t, responses[3]); !strings.Contains(got, "quotation_line") {
		t.Fatalf("quotation schema = %s", got)
	}
}

func TestSubmitWorkUploadsFilesAndRequiresRoom(t *testing.T) {
	payload := base64.StdEncoding.EncodeToString([]byte("progress report"))
	missingRoom, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "fastwork_order_submit_work",
			"arguments": map[string]any{
				"order_code": "SOD105EI",
				"files":      []any{map[string]any{"content_base64": payload, "file_name": "progress.txt"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	withRoom, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{
			"name": "fastwork_order_submit_work",
			"arguments": map[string]any{
				"order_code": "SOD105EI",
				"room_id":    "room-1",
				"files":      []any{map[string]any{"content_base64": payload, "file_name": "progress.txt"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	responses := exchange(t, string(missingRoom), string(withRoom))

	first := responses[0]["result"].(map[string]any)
	if isErr, _ := first["isError"].(bool); !isErr {
		t.Fatalf("expected room_id error, got %v", first)
	}
	got := toolText(t, responses[1])
	if !strings.Contains(got, "chats/room-1/files/a.txt") || !strings.Contains(got, "progress.txt") {
		t.Fatalf("submit work with file = %s", got)
	}
}

func TestQuotationCreateSendsPayload(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{
			"name": "fastwork_quotation_create",
			"arguments": map[string]any{
				"order_id": "order-1",
				"payload": map[string]any{
					"quotations": []any{map[string]any{
						"description":   "Chatbot AI 1 kanal",
						"deliverables":  "APK dan dokumentasi",
						"delivery_time": 7,
						"starting_date": "2026-08-01",
						"end_date":      "2026-08-07",
						"price":         500000,
					}},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	responses := exchange(t, string(body))
	got := toolText(t, responses[0])
	for _, want := range []string{`"hiring_type": "individual"`, `"type": "SINGLE"`, "500000", `"sent": true`} {
		if !strings.Contains(got, want) {
			t.Fatalf("quotation create missing %q: %s", want, got)
		}
	}
}
