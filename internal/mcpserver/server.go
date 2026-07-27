package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/igun997/fastworks-mcp/internal/chat"
	"github.com/igun997/fastworks-mcp/internal/fastwork"
	"github.com/igun997/fastworks-mcp/internal/jobboard"
	"github.com/igun997/fastworks-mcp/internal/rewards"
	"github.com/igun997/fastworks-mcp/internal/session"
)

// eventBufferSize caps how many realtime events are retained between polls.
const eventBufferSize = 500

// Options configure the MCP server.
type Options struct {
	Profile string
	Version string
	// Realtime starts the chat websocket in the background so
	// fastwork_chat_events has data to return.
	Realtime bool
	// PresenceInterval sends periodic seller presence check-ins. Zero disables.
	PresenceInterval time.Duration
	Logf             func(format string, args ...any)
}

// Server serves Fastwork tools over MCP.
type Server struct {
	version   string
	transport *Transport
	client    *fastwork.Client
	chat      *chat.Client
	bff       *chat.BFF
	jobboard  *jobboard.Client
	rewards   *rewards.Client
	socket    *chat.Socket
	store     *session.Store
	logf      func(format string, args ...any)

	mu       sync.Mutex
	events   []chat.Event
	socketUp bool
	cancel   context.CancelFunc
}

// New builds a server bound to a session profile.
func New(r io.Reader, w io.Writer, opts Options) (*Server, error) {
	store, err := session.NewStore(opts.Profile)
	if err != nil {
		return nil, err
	}
	client, err := fastwork.New(fastwork.DefaultConfig(), store)
	if err != nil {
		return nil, err
	}
	chatCfg := chat.DefaultConfig()
	chatCfg.UserAgent = client.Config().UserAgent
	chatClient, err := chat.New(chatCfg, client)
	if err != nil {
		return nil, err
	}
	bff, err := chat.NewBFF(chatCfg, client)
	if err != nil {
		return nil, err
	}
	jobboardCfg := jobboard.DefaultConfig()
	jobboardCfg.UserAgent = client.Config().UserAgent
	jobboardClient, err := jobboard.New(jobboardCfg, client)
	if err != nil {
		return nil, err
	}
	rewardsCfg := rewards.DefaultConfig()
	rewardsCfg.UserAgent = client.Config().UserAgent
	rewardsClient, err := rewards.New(rewardsCfg, client)
	if err != nil {
		return nil, err
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	version := opts.Version
	if version == "" {
		version = "dev"
	}

	s := &Server{
		version:   version,
		transport: NewTransport(r, w),
		client:    client,
		chat:      chatClient,
		bff:       bff,
		jobboard:  jobboardClient,
		rewards:   rewardsClient,
		store:     store,
		logf:      logf,
	}

	if opts.Realtime {
		if err := s.startRealtime(chatCfg, opts.PresenceInterval); err != nil {
			logf("realtime disabled: %v", err)
		}
	}
	return s, nil
}

func (s *Server) startRealtime(chatCfg chat.Config, presenceInterval time.Duration) error {
	if s.client.UserID() == "" {
		return errors.New("no session user id; run `fastworks login` first")
	}
	socket, err := chat.NewSocket(chatCfg, s.client)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	s.socket = socket
	s.socketUp = true
	s.cancel = cancel
	s.mu.Unlock()

	go func() {
		if err := socket.Run(ctx); err != nil && ctx.Err() == nil {
			s.logf("chat socket stopped: %v", err)
		}
	}()
	go func() {
		for ev := range socket.Events() {
			s.mu.Lock()
			s.events = append(s.events, ev)
			if len(s.events) > eventBufferSize {
				s.events = s.events[len(s.events)-eventBufferSize:]
			}
			s.mu.Unlock()
		}
	}()

	if presenceInterval > 0 {
		go func() {
			ticker := time.NewTicker(presenceInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if err := s.client.Presence(ctx, ""); err != nil {
						s.logf("presence failed: %v", err)
					}
				}
			}
		}()
	}
	return nil
}

// Close stops background work and persists the session.
func (s *Server) Close() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if err := s.client.Persist(); err != nil {
		s.logf("persist session: %v", err)
	}
}

// drainEvents returns buffered realtime events, optionally filtered by name.
func (s *Server) drainEvents(filter map[string]bool, limit int) []chat.Event {
	s.mu.Lock()
	defer s.mu.Unlock()

	kept := make([]chat.Event, 0, len(s.events))
	remaining := make([]chat.Event, 0)
	for _, ev := range s.events {
		if len(filter) > 0 && !filter[ev.Event] {
			remaining = append(remaining, ev)
			continue
		}
		kept = append(kept, ev)
	}
	s.events = remaining
	if limit > 0 && len(kept) > limit {
		s.events = append(kept[limit:], s.events...)
		kept = kept[:limit]
	}
	return kept
}

// socketReady reports whether the realtime socket is running.
func (s *Server) socketReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.socketUp
}

func (s *Server) socketRef() *chat.Socket {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.socket
}

// ensureSession verifies the stored token, refreshing when possible.
func (s *Server) ensureSession(ctx context.Context) error {
	if _, err := s.client.EnsureSession(ctx); err != nil {
		return err
	}
	return nil
}

func rawOrNull(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return raw
}
