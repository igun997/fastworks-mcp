package cliapp

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"strings"
	"testing"
)

func TestPermuteArgsMovesFlagsBeforePositionals(t *testing.T) {
	e := &env{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, stdin: strings.NewReader("")}
	fs := newFlagSet(e, "api")
	data := fs.String("data", "", "body")
	include := fs.Bool("include", false, "headers")

	args := []string{"POST", "/v3/test", "--data", "{}", "--include"}
	if err := parseFlags(fs, args); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if *data != "{}" {
		t.Fatalf("data = %q, want {}", *data)
	}
	if !*include {
		t.Fatal("include should be set")
	}
	positional := fs.Args()
	if len(positional) != 2 || positional[0] != "POST" || positional[1] != "/v3/test" {
		t.Fatalf("positional = %v", positional)
	}
}

func TestPermuteArgsHandlesEqualsAndTerminator(t *testing.T) {
	e := &env{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, stdin: strings.NewReader("")}
	fs := newFlagSet(e, "orders")
	status := fs.String("status", "selling", "status")
	limit := fs.Int("limit", 10, "limit")

	if err := parseFlags(fs, []string{"--status=approval", "--", "--limit", "5"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if *status != "approval" {
		t.Fatalf("status = %q", *status)
	}
	if *limit != 10 {
		t.Fatalf("limit = %d, want default 10 (after terminator)", *limit)
	}
	if got := fs.Args(); len(got) != 2 {
		t.Fatalf("positional = %v", got)
	}
}

func TestSubcommandAcceptsGlobalFlags(t *testing.T) {
	e := &env{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}, stdin: strings.NewReader(""), profile: "default"}
	fs := newFlagSet(e, "whoami")
	if err := parseFlags(fs, []string{"--json", "--profile", "work"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !e.jsonOut {
		t.Fatal("json flag not applied")
	}
	if e.profile != "work" {
		t.Fatalf("profile = %q", e.profile)
	}
}

func TestRunWithoutCommandReportsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), nil, &stdout, &stderr, strings.NewReader(""))
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("err = %v, want ErrUsage", err)
	}
	if !strings.Contains(stderr.String(), "commands:") {
		t.Fatalf("usage missing command list: %q", stderr.String())
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := Run(context.Background(), []string{"nope"}, &stdout, &stderr, strings.NewReader(""))
	if !errors.Is(err, ErrUsage) {
		t.Fatalf("err = %v, want ErrUsage", err)
	}
	if !strings.Contains(stderr.String(), `unknown command "nope"`) {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestRunVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"version"}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("version: %v", err)
	}
	if !strings.HasPrefix(stdout.String(), "fastworks ") {
		t.Fatalf("stdout = %q", stdout.String())
	}
}

func TestSessionPathUsesProfile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FASTWORKS_SESSION_DIR", dir)

	var stdout, stderr bytes.Buffer
	if err := Run(context.Background(), []string{"session", "path", "--profile", "work"}, &stdout, &stderr, strings.NewReader("")); err != nil {
		t.Fatalf("session path: %v", err)
	}
	got := strings.TrimSpace(stdout.String())
	if !strings.HasSuffix(got, "session-work.json") {
		t.Fatalf("path = %q", got)
	}
}

func TestMask(t *testing.T) {
	if got := mask("short"); got != "*****" {
		t.Fatalf("mask short = %q", got)
	}
	got := mask("abcdefghijklmnopqrstuvwxyz")
	if strings.Contains(got, "ghijklmnopqrstuv") {
		t.Fatalf("mask leaked token body: %q", got)
	}
	if !strings.Contains(got, "26 chars") {
		t.Fatalf("mask should report length: %q", got)
	}
}

func TestUsageOrHelpSwallowsHelp(t *testing.T) {
	if err := usageOrHelp(flag.ErrHelp); err != nil {
		t.Fatalf("help should be nil, got %v", err)
	}
	if err := usageOrHelp(ErrUsage); !errors.Is(err, ErrUsage) {
		t.Fatalf("err = %v", err)
	}
}
