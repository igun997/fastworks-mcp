package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func newTestChat(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	cfg := DefaultConfig()
	cfg.APIBase = server.URL + "/api"
	client, err := New(cfg, StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new chat client: %v", err)
	}
	return client
}

func TestListRoomsSendsCursorAndAuth(t *testing.T) {
	var got struct {
		Limit   int            `json:"limit"`
		RoomTS  *string        `json:"room_ts"`
		Filters map[string]any `json:"filters"`
	}
	client := newTestChat(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/rooms.list" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("authorization") != "Bearer token-1" {
			t.Errorf("authorization = %q", r.Header.Get("authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"room-1","name":"SOD1","reference_code":"ref1","unread_messages_count":2}]}`))
	})

	rooms, err := client.ListRooms(context.Background(), ListRoomsOptions{Limit: 5, RoomTS: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatalf("list rooms: %v", err)
	}
	if len(rooms) != 1 || rooms[0].ID != "room-1" || rooms[0].UnreadMessagesCount != 2 {
		t.Fatalf("rooms = %+v", rooms)
	}
	if got.Limit != 5 || got.RoomTS == nil || *got.RoomTS != "2026-01-01T00:00:00Z" {
		t.Fatalf("request body = %+v", got)
	}
	if got.Filters == nil {
		t.Fatal("filters should be present")
	}
}

func TestListMessagesDefaultsPrevLimit(t *testing.T) {
	var got map[string]any
	client := newTestChat(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","room_id":"room-1","message":"hi","message_type":"text"}]}`))
	})

	messages, err := client.ListMessages(context.Background(), "room-1", ListMessagesOptions{})
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(messages) != 1 || messages[0].Message != "hi" {
		t.Fatalf("messages = %+v", messages)
	}
	if got["prev_limit"].(float64) != 50 {
		t.Fatalf("prev_limit = %v", got["prev_limit"])
	}
}

func TestAPIErrorEnvelope(t *testing.T) {
	client := newTestChat(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"errors":{"code":"ROOM_NOT_FOUND","detail":"ROOM_NOT_FOUND"}}`))
	})

	err := client.MarkRead(context.Background(), "missing")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.Code != "ROOM_NOT_FOUND" || apiErr.StatusCode != 500 {
		t.Fatalf("api error = %+v", apiErr)
	}
}

func TestRequiredArguments(t *testing.T) {
	client := newTestChat(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request expected")
	})
	if _, err := client.ListMessages(context.Background(), "", ListMessagesOptions{}); err == nil {
		t.Fatal("expected error for empty room id")
	}
	if err := client.MarkRead(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty room id")
	}
	if err := client.Unsend(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty message id")
	}
	if _, err := client.GetRoom(context.Background(), RoomRef{}); err == nil {
		t.Fatal("expected error for empty room ref")
	}
}

func TestUnreadCount(t *testing.T) {
	client := newTestChat(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"unread_messages_count":7}}`))
	})
	count, err := client.UnreadCount(context.Background())
	if err != nil {
		t.Fatalf("unread: %v", err)
	}
	if count != 7 {
		t.Fatalf("count = %d", count)
	}
}

func TestNewSocketRequiresUserID(t *testing.T) {
	if _, err := NewSocket(DefaultConfig(), StaticToken{Token: "t"}); err == nil {
		t.Fatal("expected error without user id")
	}
	socket, err := NewSocket(DefaultConfig(), StaticToken{Token: "t", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	if socket.Topic() != "user:user-1" {
		t.Fatalf("topic = %q", socket.Topic())
	}
	endpoint, err := socket.endpoint()
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	if endpoint != "wss://chat-api.fastwork.id/socket/websocket?token=t&vsn=2.0.0" {
		t.Fatalf("endpoint = %q", endpoint)
	}
}
