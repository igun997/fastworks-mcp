// Command fastworks-mcp serves Fastwork seller tools over the Model Context
// Protocol on stdio. Authenticate first with `fastworks login`.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/igun997/fastworks-mcp/internal/mcpserver"
	"github.com/igun997/fastworks-mcp/internal/session"
)

// version is overridable at build time with -ldflags.
var version = "dev"

func main() {
	profile := flag.String("profile", envOr("FASTWORKS_PROFILE", session.DefaultProfile), "session profile name")
	realtime := flag.Bool("realtime", true, "keep the chat websocket open for fastwork_chat_events and fastwork_chat_send")
	presence := flag.Duration("presence", 0, "send seller presence check-ins on this interval (e.g. 30m); 0 disables")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println("fastworks-mcp", version)
		return
	}

	logger := log.New(os.Stderr, "fastworks-mcp: ", log.LstdFlags)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server, err := mcpserver.New(os.Stdin, os.Stdout, mcpserver.Options{
		Profile:          *profile,
		Version:          version,
		Realtime:         *realtime,
		PresenceInterval: *presence,
		Logf:             func(format string, args ...any) { logger.Printf(format, args...) },
	})
	if err != nil {
		logger.Fatalf("startup: %v", err)
	}

	if err := server.Serve(ctx); err != nil {
		logger.Fatalf("serve: %v", err)
	}
	// Give background goroutines a moment to flush.
	time.Sleep(50 * time.Millisecond)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
