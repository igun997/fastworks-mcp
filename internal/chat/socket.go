package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Phoenix protocol constants used by the chat service.
const (
	socketVersion     = "2.0.0"
	heartbeatInterval = 10 * time.Second
	writeTimeout      = 10 * time.Second
	replyTimeout      = 20 * time.Second
)

// Realtime event names pushed on the user channel.
const (
	EventNewMessage         = "new_message_received"
	EventMessageUpdated     = "message_updated"
	EventRoomUpdated        = "room_updated"
	EventReadReceiptUpdated = "read_receive_updated"
	EventUnreadCountUpdated = "unread_messages_count_updated"
	EventOrderUpdated       = "order_updated"
	EventSocketStateChanged = "socket_state_changed"
)

// Event is one realtime message from the chat socket.
type Event struct {
	Event    string          `json:"event"`
	Topic    string          `json:"topic"`
	Payload  json.RawMessage `json:"payload"`
	Received time.Time       `json:"received_at"`
}

// SendMessageInput is a chat message to push over the socket.
type SendMessageInput struct {
	RoomID          string          `json:"room_id"`
	Message         string          `json:"message"`
	MessageType     string          `json:"message_type,omitempty"`
	Data            json.RawMessage `json:"data,omitempty"`
	ParentMessageID string          `json:"parent_message_id,omitempty"`
}

// Socket is a Phoenix channel client for the chat user topic.
type Socket struct {
	cfg    Config
	tokens TokenSource

	mu      sync.Mutex
	conn    *websocket.Conn
	refSeq  int
	pending map[string]chan json.RawMessage
	closed  bool

	events chan Event
	done   chan struct{}
	once   sync.Once

	joinRef string
	topic   string
}

// NewSocket builds an unconnected socket client.
func NewSocket(cfg Config, tokens TokenSource) (*Socket, error) {
	if tokens == nil {
		return nil, errors.New("chat socket: nil token source")
	}
	if cfg.SocketBase == "" {
		cfg.SocketBase = DefaultSocketBase
	}
	if tokens.UserID() == "" {
		return nil, errors.New("chat socket: user id is required")
	}
	return &Socket{
		cfg:     cfg,
		tokens:  tokens,
		pending: map[string]chan json.RawMessage{},
		events:  make(chan Event, 256),
		done:    make(chan struct{}),
		topic:   "user:" + tokens.UserID(),
	}, nil
}

// Events returns the realtime event stream. It is closed when the socket stops.
func (s *Socket) Events() <-chan Event { return s.events }

// Topic returns the joined channel topic.
func (s *Socket) Topic() string { return s.topic }

// Run connects, joins the user channel, and pumps events until ctx is done.
// It reconnects with backoff on transport errors.
func (s *Socket) Run(ctx context.Context) error {
	defer s.once.Do(func() { close(s.events) })

	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := s.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.emit(Event{
			Event:    EventSocketStateChanged,
			Topic:    s.topic,
			Payload:  json.RawMessage(fmt.Sprintf(`{"state":"disconnected","error":%q}`, errText(err))),
			Received: time.Now().UTC(),
		})

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (s *Socket) session(ctx context.Context) error {
	endpoint, err := s.endpoint()
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{HandshakeTimeout: 20 * time.Second}
	header := http.Header{}
	header.Set("origin", strings.TrimSuffix(s.cfg.Referer, "/"))
	if s.cfg.UserAgent != "" {
		header.Set("user-agent", s.cfg.UserAgent)
	}

	conn, resp, err := dialer.DialContext(ctx, endpoint, header)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("chat socket dial: %w (http %d)", err, resp.StatusCode)
		}
		return fmt.Errorf("chat socket dial: %w", err)
	}

	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()
	defer func() {
		conn.Close()
		s.mu.Lock()
		s.conn = nil
		for ref, ch := range s.pending {
			close(ch)
			delete(s.pending, ref)
		}
		s.mu.Unlock()
	}()

	readCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		<-readCtx.Done()
		conn.SetReadDeadline(time.Now())
	}()

	// Phoenix matches channel pushes on join_ref, so the join reference has to
	// be reused for every later push on the topic.
	joinRef := s.nextRef()
	joinReply := make(chan json.RawMessage, 1)
	s.mu.Lock()
	s.joinRef = joinRef
	s.pending[joinRef] = joinReply
	s.mu.Unlock()

	if err := s.write([]any{joinRef, joinRef, s.topic, "phx_join", map[string]any{}}); err != nil {
		return err
	}

	readErrs := make(chan error, 1)
	go func() {
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				readErrs <- err
				return
			}
			s.dispatch(raw)
		}
	}()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-readErrs:
		return fmt.Errorf("chat socket read: %w", err)
	case <-time.After(replyTimeout):
		return errors.New("chat socket: join timed out")
	case reply, ok := <-joinReply:
		if !ok {
			return errors.New("chat socket: closed during join")
		}
		var envelope struct {
			Status   string          `json:"status"`
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal(reply, &envelope); err != nil {
			return fmt.Errorf("chat socket: decode join reply: %w", err)
		}
		if envelope.Status != "ok" {
			return fmt.Errorf("chat socket: join rejected (%s): %s", envelope.Status, string(envelope.Response))
		}
	}

	s.emit(Event{
		Event:    EventSocketStateChanged,
		Topic:    s.topic,
		Payload:  json.RawMessage(`{"state":"connected"}`),
		Received: time.Now().UTC(),
	})

	go s.heartbeat(readCtx)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-readErrs:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("chat socket read: %w", err)
	}
}

func (s *Socket) endpoint() (string, error) {
	base := strings.TrimSuffix(s.cfg.SocketBase, "/")
	if !strings.HasSuffix(base, "/websocket") {
		base += "/websocket"
	}
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("chat socket endpoint: %w", err)
	}
	q := u.Query()
	q.Set("vsn", socketVersion)
	q.Set("token", s.tokens.AccessToken())
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *Socket) heartbeat(ctx context.Context) {
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.write([]any{nil, s.nextRef(), "phoenix", "heartbeat", map[string]any{}}); err != nil {
				return
			}
		}
	}
}

// SendMessage pushes a message on the user channel and waits for the reply.
func (s *Socket) SendMessage(ctx context.Context, input SendMessageInput) (json.RawMessage, error) {
	if input.RoomID == "" {
		return nil, errors.New("chat send_message: room id is required")
	}
	if strings.TrimSpace(input.Message) == "" && input.MessageType == "" {
		return nil, errors.New("chat send_message: message is required")
	}
	if input.MessageType == "" {
		input.MessageType = "text"
	}

	payload := map[string]any{
		"room_id":           input.RoomID,
		"message":           input.Message,
		"message_type":      input.MessageType,
		"data":              nilIfEmpty(input.Data),
		"parent_message_id": nilIfBlank(input.ParentMessageID),
	}

	ref := s.nextRef()
	replies := make(chan json.RawMessage, 1)
	s.mu.Lock()
	if s.conn == nil {
		s.mu.Unlock()
		return nil, errors.New("chat send_message: socket not connected")
	}
	joinRef := s.joinRef
	s.pending[ref] = replies
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, ref)
		s.mu.Unlock()
	}()

	if err := s.write([]any{joinRef, ref, s.topic, "send_message", payload}); err != nil {
		return nil, err
	}

	timer := time.NewTimer(replyTimeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, errors.New("chat send_message: timed out waiting for reply")
	case reply, ok := <-replies:
		if !ok {
			return nil, errors.New("chat send_message: socket closed before reply")
		}
		var envelope struct {
			Status   string          `json:"status"`
			Response json.RawMessage `json:"response"`
		}
		if err := json.Unmarshal(reply, &envelope); err != nil {
			return reply, fmt.Errorf("chat send_message: decode reply: %w", err)
		}
		if envelope.Status != "ok" {
			return envelope.Response, fmt.Errorf("chat send_message: reply status %q: %s", envelope.Status, string(envelope.Response))
		}
		return envelope.Response, nil
	}
}

func (s *Socket) dispatch(raw []byte) {
	var frame []json.RawMessage
	if err := json.Unmarshal(raw, &frame); err != nil || len(frame) < 5 {
		return
	}
	var ref, topic, event string
	_ = json.Unmarshal(frame[1], &ref)
	_ = json.Unmarshal(frame[2], &topic)
	_ = json.Unmarshal(frame[3], &event)
	payload := frame[4]

	if event == "phx_reply" {
		s.mu.Lock()
		ch, ok := s.pending[ref]
		if ok {
			delete(s.pending, ref)
		}
		s.mu.Unlock()
		if ok {
			ch <- payload
			close(ch)
		}
		return
	}
	if topic == "phoenix" {
		return
	}
	s.emit(Event{Event: event, Topic: topic, Payload: payload, Received: time.Now().UTC()})
}

func (s *Socket) emit(ev Event) {
	select {
	case s.events <- ev:
	default:
		// Drop the oldest event rather than blocking the reader loop.
		select {
		case <-s.events:
		default:
		}
		select {
		case s.events <- ev:
		default:
		}
	}
}

func (s *Socket) write(frame []any) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("chat socket encode: %w", err)
	}
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return errors.New("chat socket: not connected")
	}
	if err := conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return fmt.Errorf("chat socket deadline: %w", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
		return fmt.Errorf("chat socket write: %w", err)
	}
	return nil
}

func (s *Socket) nextRef() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refSeq++
	return strconv.Itoa(s.refSeq + 1)
}

func nilIfEmpty(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}

func nilIfBlank(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// SendImage posts an uploaded image to a room. galleryID groups several images
// sent together; pass an empty string to generate one.
func (s *Socket) SendImage(ctx context.Context, roomID string, upload *ImageUpload, fileName, galleryID string) (json.RawMessage, error) {
	if upload == nil || upload.ImageObjectKey == "" {
		return nil, errors.New("chat send image: upload result is required")
	}
	if galleryID == "" {
		id, err := NewGalleryID()
		if err != nil {
			return nil, err
		}
		galleryID = id
	}
	if fileName == "" {
		fileName = "image"
	}
	data, err := json.Marshal(map[string]any{
		"file_name":    fileName,
		"url":          upload.ImageObjectKey,
		"thumbnailUrl": upload.ThumbnailObjectKey,
		"gallery_id":   galleryID,
	})
	if err != nil {
		return nil, fmt.Errorf("chat send image: encode data: %w", err)
	}
	return s.SendMessage(ctx, SendMessageInput{
		RoomID:      roomID,
		Message:     "IMAGE",
		MessageType: "image",
		Data:        data,
	})
}

// SendFile posts an uploaded file to a room.
func (s *Socket) SendFile(ctx context.Context, roomID string, upload *FileUpload, fileName, contentType string, size int) (json.RawMessage, error) {
	if upload == nil || upload.FileObjectKey == "" {
		return nil, errors.New("chat send file: upload result is required")
	}
	if fileName == "" {
		fileName = "file"
	}
	if contentType == "" {
		contentType = ContentTypeFor(fileName)
	}
	data, err := json.Marshal(map[string]any{
		"file_name": fileName,
		"file_type": contentType,
		"size":      size,
		"url":       upload.FileObjectKey,
	})
	if err != nil {
		return nil, fmt.Errorf("chat send file: encode data: %w", err)
	}
	return s.SendMessage(ctx, SendMessageInput{
		RoomID:      roomID,
		Message:     "FILE",
		MessageType: "file",
		Data:        data,
	})
}
