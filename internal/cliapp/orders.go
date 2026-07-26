package cliapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/igun997/fastworks-mcp/internal/fastwork"
)

func runOrders(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "orders")
	status := fs.String("status", "selling", "order status: selling, approval, or a numeric status")
	page := fs.Int("page", 1, "page number")
	limit := fs.Int("limit", 10, "page size")
	userID := fs.String("user", "", "user id (defaults to the session user)")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks orders [--status selling|approval] [--page N] [--limit N]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	orderStatus, err := fastwork.ParseOrderStatus(*status)
	if err != nil {
		return err
	}

	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return err
	}
	list, err := client.MyOrders(ctx, *userID, fastwork.OrderListOptions{
		Status:   orderStatus,
		Page:     *page,
		PageSize: *limit,
	})
	if err != nil {
		return err
	}
	if err := client.Persist(); err != nil {
		fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
	}

	if e.jsonOut {
		return writeJSON(e, list)
	}
	meta := list.Metadata
	fmt.Fprintf(e.stdout, "status %d  page %d/%d  items %d\n\n", int(orderStatus), meta.Page, maxInt(meta.TotalPages, 1), meta.TotalItems)
	if len(list.Data) == 0 {
		fmt.Fprintln(e.stdout, "no orders on this page")
		return nil
	}
	for i, raw := range list.Data {
		fmt.Fprintf(e.stdout, "--- order %d ---\n", i+1)
		printBody(e, raw)
	}
	return nil
}

func runNotifications(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "notifications")
	limit := fs.Int("limit", 10, "maximum notifications to print")
	orderOnly := fs.Bool("orders-only", false, "keep only order-related notifications")
	markSeen := fs.Bool("mark-seen", false, "mark the feed as seen after printing")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return err
	}
	feed, err := client.Notifications(ctx)
	if err != nil {
		return err
	}

	items := feed.List
	if *orderOnly {
		filtered := items[:0:0]
		for _, item := range items {
			if strings.EqualFold(item.ResourceType, "order") {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}
	if *limit > 0 && len(items) > *limit {
		items = items[:*limit]
	}

	if e.jsonOut {
		if err := writeJSON(e, items); err != nil {
			return err
		}
	} else if len(items) == 0 {
		fmt.Fprintln(e.stdout, "no notifications")
	} else {
		for _, item := range items {
			seen := " "
			if !item.Seen {
				seen = "*"
			}
			fmt.Fprintf(e.stdout, "%s %s  %-8s %-10s %s\n", seen, item.CreatedAt, item.ResourceType, item.ResourceCode, oneLine(item.Header))
			if item.Body != "" {
				fmt.Fprintf(e.stdout, "    %s\n", oneLine(item.Body))
			}
		}
	}

	if *markSeen {
		if err := client.MarkNotificationsSeen(ctx); err != nil {
			return err
		}
		fmt.Fprintln(e.stderr, "feed marked as seen")
	}
	return client.Persist()
}

func runServices(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "services")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return err
	}
	data, err := client.MyServices(ctx)
	if err != nil {
		return err
	}
	if err := client.Persist(); err != nil {
		fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
	}

	if e.jsonOut {
		printBody(e, data)
		return nil
	}
	var services []struct {
		Main struct {
			ID     string `json:"id"`
			Title  string `json:"title"`
			Slug   string `json:"slug"`
			Status int    `json:"status"`
			Show   bool   `json:"show"`
		} `json:"main"`
	}
	if err := json.Unmarshal(data, &services); err != nil {
		printBody(e, data)
		return nil
	}
	for _, s := range services {
		fmt.Fprintf(e.stdout, "%s  status=%d show=%t  %s\n", s.Main.ID, s.Main.Status, s.Main.Show, s.Main.Title)
	}
	fmt.Fprintf(e.stdout, "\n%d service(s)\n", len(services))
	return nil
}

func runGraphQL(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "graphql")
	queryFlag := fs.String("query", "", "GraphQL query text")
	queryFile := fs.String("query-file", "", "read query from file, - for stdin")
	varsFlag := fs.String("variables", "", "variables as JSON object")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, `usage: fastworks graphql --query 'query { user { id, credits } }'`)
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	query := *queryFlag
	switch {
	case *queryFile == "-":
		raw, err := readAll(e.stdin)
		if err != nil {
			return fmt.Errorf("read query from stdin: %w", err)
		}
		query = string(raw)
	case *queryFile != "":
		raw, err := os.ReadFile(*queryFile)
		if err != nil {
			return fmt.Errorf("read query file: %w", err)
		}
		query = string(raw)
	}
	if strings.TrimSpace(query) == "" {
		if rest := fs.Args(); len(rest) > 0 {
			query = strings.Join(rest, " ")
		}
	}
	if strings.TrimSpace(query) == "" {
		fs.Usage()
		return ErrUsage
	}

	variables := map[string]any{}
	if *varsFlag != "" {
		if err := json.Unmarshal([]byte(*varsFlag), &variables); err != nil {
			return fmt.Errorf("parse --variables: %w", err)
		}
	}

	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return err
	}
	data, queryErr := client.GraphQL(ctx, query, variables, nil)
	if err := client.Persist(); err != nil {
		fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
	}
	if len(data) > 0 {
		printBody(e, data)
	}
	return queryErr
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	if len(s) > 160 {
		return s[:160] + "…"
	}
	return s
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
