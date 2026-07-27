package cliapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/igun997/fastworks-mcp/internal/chat"
	"github.com/igun997/fastworks-mcp/internal/fastwork"
)

func (e *env) newChatClients(ctx context.Context) (*fastwork.Client, *chat.Client, error) {
	client, _, err := e.newClient()
	if err != nil {
		return nil, nil, err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return nil, nil, err
	}
	chatClient, err := chat.New(e.chatConfig(client), client)
	if err != nil {
		return nil, nil, err
	}
	return client, chatClient, nil
}

func (e *env) chatConfig(client *fastwork.Client) chat.Config {
	cfg := chat.DefaultConfig()
	cfg.UserAgent = client.Config().UserAgent
	return cfg
}

// newChatBFF returns the chat web app backend client, used for attachments,
// work submissions, and quotations.
func (e *env) newChatBFF(ctx context.Context) (*fastwork.Client, *chat.BFF, error) {
	client, err := e.authedClient(ctx)
	if err != nil {
		return nil, nil, err
	}
	bff, err := chat.NewBFF(e.chatConfig(client), client)
	if err != nil {
		return nil, nil, err
	}
	return client, bff, nil
}

// newChatSocket starts the realtime socket and waits for the channel join.
func (e *env) newChatSocket(ctx context.Context, client *fastwork.Client) (*chat.Socket, error) {
	socket, err := chat.NewSocket(e.chatConfig(client), client)
	if err != nil {
		return nil, err
	}
	go func() { _ = socket.Run(ctx) }()
	if err := waitForSocket(ctx, socket, 20*time.Second); err != nil {
		return nil, err
	}
	return socket, nil
}

func runChat(ctx context.Context, e *env, args []string) error {
	sub := "rooms"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "rooms":
		return chatRooms(ctx, e, args)
	case "room":
		return chatRoom(ctx, e, args)
	case "messages":
		return chatMessages(ctx, e, args)
	case "send":
		return chatSend(ctx, e, args)
	case "read":
		return chatRead(ctx, e, args)
	case "unsend":
		return chatUnsend(ctx, e, args)
	case "unread":
		return chatUnread(ctx, e, args)
	case "media":
		return chatMedia(ctx, e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown chat subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: rooms, room, messages, send, read, unsend, unread, media")
		return ErrUsage
	}
}

func chatRooms(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat rooms")
	limit := fs.Int("limit", 25, "rooms per page")
	cursor := fs.String("before", "", "room_ts cursor for the next page")
	unreadOnly := fs.Bool("unread", false, "only rooms with unread messages")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	_, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	rooms, err := chatClient.ListRooms(ctx, chat.ListRoomsOptions{Limit: *limit, RoomTS: *cursor})
	if err != nil {
		return err
	}
	if *unreadOnly {
		filtered := rooms[:0:0]
		for _, room := range rooms {
			if room.UnreadMessagesCount > 0 || room.UnreadCount > 0 {
				filtered = append(filtered, room)
			}
		}
		rooms = filtered
	}
	if e.jsonOut {
		return writeJSON(e, rooms)
	}
	for _, room := range rooms {
		fmt.Fprintf(e.stdout, "%s  ref=%-12s unread=%-3d last=%s  %s\n",
			room.ID, room.ReferenceCode, room.UnreadMessagesCount, room.LastMessageAt, room.Name)
	}
	fmt.Fprintf(e.stdout, "\n%d room(s)\n", len(rooms))
	return nil
}

func chatRoom(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat room")
	roomID := fs.String("room", "", "room id")
	ref := fs.String("ref", "", "room reference code")
	orderCode := fs.String("order-code", "", "order code")
	orderID := fs.String("order", "", "order id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *roomID == "" && *ref == "" && *orderCode == "" && *orderID == "" && len(rest) > 0 {
		*roomID = rest[0]
	}

	_, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	data, err := chatClient.GetRoom(ctx, chat.RoomRef{
		RoomID:        *roomID,
		ReferenceCode: *ref,
		OrderCode:     *orderCode,
		OrderID:       *orderID,
	})
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func chatMessages(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat messages")
	roomID := fs.String("room", "", "room id")
	limit := fs.Int("limit", 30, "number of previous messages")
	next := fs.Int("next", 0, "number of following messages when using --from")
	from := fs.String("from", "", "cursor message id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *roomID == "" && len(rest) > 0 {
		*roomID = rest[0]
	}

	client, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	messages, err := chatClient.ListMessages(ctx, *roomID, chat.ListMessagesOptions{
		PrevLimit: *limit,
		NextLimit: *next,
		MessageID: *from,
	})
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, messages)
	}
	me := client.UserID()
	for _, msg := range messages {
		who := "them"
		if msg.UserID == me {
			who = "me"
		}
		fmt.Fprintf(e.stdout, "%s  %-4s %-8s %s\n", msg.InsertedAt, who, msg.MessageType, oneLine(msg.Message))
	}
	fmt.Fprintf(e.stdout, "\n%d message(s)\n", len(messages))
	return nil
}

func chatSend(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat send")
	roomID := fs.String("room", "", "room id")
	message := fs.String("message", "", "message text")
	messageType := fs.String("type", "text", "message type")
	parent := fs.String("reply-to", "", "parent message id")
	stdin := fs.Bool("stdin", false, "read message text from stdin")
	image := fs.String("image", "", "local image path to upload and send")
	file := fs.String("file", "", "local file path to upload and send")
	name := fs.String("name", "", "file name shown in chat (defaults to the base name)")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks chat send --room ROOM_ID --message TEXT")
		fmt.Fprintln(e.stderr, "       fastworks chat send --room ROOM_ID --image progress.png")
		fmt.Fprintln(e.stderr, "       fastworks chat send --room ROOM_ID --file report.pdf")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *message == "" && len(rest) > 0 {
		*message = strings.Join(rest, " ")
	}
	if *stdin {
		raw, err := readAll(e.stdin)
		if err != nil {
			return fmt.Errorf("read message from stdin: %w", err)
		}
		*message = strings.TrimRight(string(raw), "\r\n")
	}
	attachment := *image
	if attachment == "" {
		attachment = *file
	}
	if *roomID == "" || (attachment == "" && strings.TrimSpace(*message) == "") {
		fs.Usage()
		return ErrUsage
	}

	client, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var upload any
	var payload []byte
	fileName := *name
	if attachment != "" {
		payload, err = os.ReadFile(attachment)
		if err != nil {
			return fmt.Errorf("read attachment: %w", err)
		}
		if fileName == "" {
			fileName = filepath.Base(attachment)
		}
		if *image != "" {
			upload, err = bff.UploadImage(runCtx, *roomID, fileName, "", payload)
		} else {
			upload, err = bff.UploadFile(runCtx, *roomID, fileName, "", payload)
		}
		if err != nil {
			return err
		}
	}

	socket, err := e.newChatSocket(runCtx, client)
	if err != nil {
		return err
	}

	var reply json.RawMessage
	switch typed := upload.(type) {
	case *chat.ImageUpload:
		reply, err = socket.SendImage(runCtx, *roomID, typed, fileName, "")
	case *chat.FileUpload:
		reply, err = socket.SendFile(runCtx, *roomID, typed, fileName, "", len(payload))
	default:
		reply, err = socket.SendMessage(runCtx, chat.SendMessageInput{
			RoomID:          *roomID,
			Message:         *message,
			MessageType:     *messageType,
			ParentMessageID: *parent,
		})
	}
	if err != nil {
		return err
	}

	// Send an optional caption after the attachment, matching the web app.
	if upload != nil && strings.TrimSpace(*message) != "" {
		if _, err := socket.SendMessage(runCtx, chat.SendMessageInput{RoomID: *roomID, Message: *message}); err != nil {
			return err
		}
	}
	if len(reply) > 0 {
		printBody(e, reply)
		return nil
	}
	fmt.Fprintln(e.stdout, "message sent")
	return nil
}

func chatMedia(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat media")
	roomID := fs.String("room", "", "room id")
	limit := fs.Int("limit", 20, "maximum items")
	files := fs.Bool("files", false, "list files instead of images")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *roomID == "" && len(rest) > 0 {
		*roomID = rest[0]
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	var data json.RawMessage
	if *files {
		data, err = bff.RoomFiles(ctx, *roomID, *limit)
	} else {
		data, err = bff.RoomMedia(ctx, *roomID, *limit)
	}
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func chatRead(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat read")
	roomID := fs.String("room", "", "room id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *roomID == "" && len(rest) > 0 {
		*roomID = rest[0]
	}
	_, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	if err := chatClient.MarkRead(ctx, *roomID); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "room %s marked as read\n", *roomID)
	return nil
}

func chatUnsend(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat unsend")
	messageID := fs.String("message", "", "message id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *messageID == "" && len(rest) > 0 {
		*messageID = rest[0]
	}
	_, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	if err := chatClient.Unsend(ctx, *messageID); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "message %s unsent\n", *messageID)
	return nil
}

func chatUnread(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "chat unread")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	_, chatClient, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	count, err := chatClient.UnreadCount(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, map[string]int{"unread_messages_count": count})
	}
	fmt.Fprintf(e.stdout, "%d\n", count)
	return nil
}

// waitForSocket blocks until the socket reports a connected state.
func waitForSocket(ctx context.Context, socket *chat.Socket, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return fmt.Errorf("chat socket: not connected after %s", timeout)
		case ev, ok := <-socket.Events():
			if !ok {
				return fmt.Errorf("chat socket: closed before connecting")
			}
			if ev.Event != chat.EventSocketStateChanged {
				continue
			}
			var state struct {
				State string `json:"state"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(ev.Payload, &state); err != nil {
				continue
			}
			if state.State == "connected" {
				return nil
			}
			if state.Error != "" {
				return fmt.Errorf("chat socket: %s", state.Error)
			}
		}
	}
}

func runWatch(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "watch")
	webhook := fs.String("webhook", "", "POST each event as JSON to this URL")
	events := fs.String("events", "", "comma-separated event filter (default all)")
	presenceEvery := fs.Duration("presence", 0, "also send seller presence on this interval")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks watch [--webhook URL] [--events new_message_received,order_updated]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	client, _, err := e.newChatClients(ctx)
	if err != nil {
		return err
	}
	socket, err := chat.NewSocket(e.chatConfig(client), client)
	if err != nil {
		return err
	}

	allowed := map[string]bool{}
	for _, name := range strings.Split(*events, ",") {
		if name = strings.TrimSpace(name); name != "" {
			allowed[name] = true
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = socket.Run(runCtx) }()

	if *presenceEvery > 0 {
		go func() {
			ticker := time.NewTicker(*presenceEvery)
			defer ticker.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
					if err := client.Presence(runCtx, ""); err != nil {
						fmt.Fprintf(e.stderr, "presence failed: %v\n", err)
					}
				}
			}
		}()
	}

	poster := &http.Client{Timeout: 15 * time.Second}
	for {
		select {
		case <-runCtx.Done():
			return nil
		case ev, ok := <-socket.Events():
			if !ok {
				return nil
			}
			if len(allowed) > 0 && !allowed[ev.Event] {
				continue
			}
			line, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintln(e.stdout, string(line))
			if *webhook != "" {
				if err := postWebhook(runCtx, poster, *webhook, line); err != nil {
					fmt.Fprintf(e.stderr, "webhook failed: %v\n", err)
				}
			}
		}
	}
}

func postWebhook(ctx context.Context, client *http.Client, url string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook %s returned http %d", url, resp.StatusCode)
	}
	return nil
}
