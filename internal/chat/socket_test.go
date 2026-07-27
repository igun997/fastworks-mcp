package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// phoenixStub speaks just enough of the Phoenix v2 protocol to test the client.
type phoenixStub struct {
	server *httptest.Server
	joined chan string
	sends  chan map[string]any
}

func newPhoenixStub(t *testing.T, sendStatus string) *phoenixStub {
	t.Helper()
	stub := &phoenixStub{joined: make(chan string, 1), sends: make(chan map[string]any, 4)}
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/websocket") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("token") == "" {
			http.Error(w, "missing token", http.StatusUnauthorized)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var frame []json.RawMessage
			if err := json.Unmarshal(raw, &frame); err != nil || len(frame) < 5 {
				continue
			}
			var joinRef, ref, topic, event string
			_ = json.Unmarshal(frame[0], &joinRef)
			_ = json.Unmarshal(frame[1], &ref)
			_ = json.Unmarshal(frame[2], &topic)
			_ = json.Unmarshal(frame[3], &event)

			switch event {
			case "phx_join":
				stub.joined <- topic
				reply, _ := json.Marshal([]any{joinRef, ref, topic, "phx_reply", map[string]any{"status": "ok", "response": map[string]any{}}})
				_ = conn.WriteMessage(websocket.TextMessage, reply)
				// Push a realtime event right after the join.
				push, _ := json.Marshal([]any{nil, nil, topic, EventNewMessage, map[string]any{"message": "hello"}})
				_ = conn.WriteMessage(websocket.TextMessage, push)
			case "send_message":
				var payload map[string]any
				_ = json.Unmarshal(frame[4], &payload)
				stub.sends <- payload
				body := map[string]any{"status": sendStatus, "response": map[string]any{"id": "message-1"}}
				if sendStatus != "ok" {
					body["response"] = map[string]any{"code": "USER_NOT_ROOM_MEMBER"}
				}
				reply, _ := json.Marshal([]any{joinRef, ref, topic, "phx_reply", body})
				_ = conn.WriteMessage(websocket.TextMessage, reply)
			}
		}
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

func (p *phoenixStub) config() Config {
	cfg := DefaultConfig()
	cfg.SocketBase = "ws" + strings.TrimPrefix(p.server.URL, "http") + "/socket"
	return cfg
}

// waitConnected drains events until the socket reports connected and returns
// any other events seen along the way (ordering between the join reply and the
// first server push is not guaranteed).
func waitConnected(t *testing.T, socket *Socket) []Event {
	t.Helper()
	var others []Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("socket did not connect")
		case ev, ok := <-socket.Events():
			if !ok {
				t.Fatal("event channel closed")
			}
			if ev.Event == EventSocketStateChanged && strings.Contains(string(ev.Payload), "connected") {
				return others
			}
			others = append(others, ev)
		}
	}
}

// nextEvent returns the next non-state event, including ones already drained.
func nextEvent(t *testing.T, socket *Socket, buffered []Event) Event {
	t.Helper()
	for _, ev := range buffered {
		if ev.Event != EventSocketStateChanged {
			return ev
		}
	}
	for {
		select {
		case ev, ok := <-socket.Events():
			if !ok {
				t.Fatal("event channel closed")
			}
			if ev.Event == EventSocketStateChanged {
				continue
			}
			return ev
		case <-time.After(3 * time.Second):
			t.Fatal("no realtime event received")
		}
	}
}

func TestSocketJoinAndReceive(t *testing.T) {
	stub := newPhoenixStub(t, "ok")
	socket, err := NewSocket(stub.config(), StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = socket.Run(ctx) }()

	buffered := waitConnected(t, socket)
	select {
	case topic := <-stub.joined:
		if topic != "user:user-1" {
			t.Fatalf("joined topic = %q", topic)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no join received")
	}

	if ev := nextEvent(t, socket, buffered); ev.Event != EventNewMessage {
		t.Fatalf("event = %q, want %q", ev.Event, EventNewMessage)
	}
}

func TestSocketSendMessage(t *testing.T) {
	stub := newPhoenixStub(t, "ok")
	socket, err := NewSocket(stub.config(), StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = socket.Run(ctx) }()
	_ = waitConnected(t, socket)

	reply, err := socket.SendMessage(ctx, SendMessageInput{RoomID: "room-1", Message: "hi"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if !strings.Contains(string(reply), "message-1") {
		t.Fatalf("reply = %s", reply)
	}

	select {
	case payload := <-stub.sends:
		if payload["room_id"] != "room-1" || payload["message"] != "hi" || payload["message_type"] != "text" {
			t.Fatalf("payload = %+v", payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("send payload not observed")
	}
}

func TestSocketSendMessageError(t *testing.T) {
	stub := newPhoenixStub(t, "error")
	socket, err := NewSocket(stub.config(), StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = socket.Run(ctx) }()
	_ = waitConnected(t, socket)

	if _, err := socket.SendMessage(ctx, SendMessageInput{RoomID: "room-1", Message: "hi"}); err == nil {
		t.Fatal("expected error reply")
	}
}

func TestSendMessageValidation(t *testing.T) {
	socket, err := NewSocket(DefaultConfig(), StaticToken{Token: "t", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	if _, err := socket.SendMessage(context.Background(), SendMessageInput{Message: "hi"}); err == nil {
		t.Fatal("expected error without room id")
	}
	if _, err := socket.SendMessage(context.Background(), SendMessageInput{RoomID: "room-1", Message: "hi"}); err == nil {
		t.Fatal("expected error when not connected")
	}
}

func TestSocketSendImageAndFilePayloads(t *testing.T) {
	stub := newPhoenixStub(t, "ok")
	socket, err := NewSocket(stub.config(), StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = socket.Run(ctx) }()
	_ = waitConnected(t, socket)

	if _, err := socket.SendImage(ctx, "room-1", &ImageUpload{
		ImageObjectKey:     "chats/r1/images/a.png",
		ThumbnailObjectKey: "chats/r1/images/b.png",
	}, "cover.png", ""); err != nil {
		t.Fatalf("send image: %v", err)
	}

	select {
	case payload := <-stub.sends:
		if payload["message_type"] != "image" || payload["message"] != "IMAGE" {
			t.Fatalf("image payload = %+v", payload)
		}
		data, ok := payload["data"].(map[string]any)
		if !ok {
			t.Fatalf("data = %T", payload["data"])
		}
		if data["url"] != "chats/r1/images/a.png" || data["thumbnailUrl"] != "chats/r1/images/b.png" {
			t.Fatalf("image data = %+v", data)
		}
		if data["file_name"] != "cover.png" {
			t.Fatalf("file name = %v", data["file_name"])
		}
		if id, _ := data["gallery_id"].(string); len(id) != 36 {
			t.Fatalf("gallery id = %v", data["gallery_id"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("image send not observed")
	}

	if _, err := socket.SendFile(ctx, "room-1", &FileUpload{FileObjectKey: "chats/r1/files/a.pdf"}, "report.pdf", "", 4096); err != nil {
		t.Fatalf("send file: %v", err)
	}
	select {
	case payload := <-stub.sends:
		if payload["message_type"] != "file" || payload["message"] != "FILE" {
			t.Fatalf("file payload = %+v", payload)
		}
		data, _ := payload["data"].(map[string]any)
		if data["url"] != "chats/r1/files/a.pdf" || data["file_type"] != "application/pdf" {
			t.Fatalf("file data = %+v", data)
		}
		if size, _ := data["size"].(float64); int(size) != 4096 {
			t.Fatalf("size = %v", data["size"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("file send not observed")
	}
}

func TestSendAttachmentValidation(t *testing.T) {
	socket, err := NewSocket(DefaultConfig(), StaticToken{Token: "t", User: "user-1"})
	if err != nil {
		t.Fatalf("new socket: %v", err)
	}
	if _, err := socket.SendImage(context.Background(), "room-1", nil, "a.png", ""); err == nil {
		t.Fatal("expected error without upload result")
	}
	if _, err := socket.SendFile(context.Background(), "room-1", &FileUpload{}, "a.pdf", "", 1); err == nil {
		t.Fatal("expected error without object key")
	}
}
