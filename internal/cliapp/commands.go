package cliapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/igun997/fastworks-mcp/internal/fastwork"
	"github.com/igun997/fastworks-mcp/internal/session"
)

func getenv(key string) string { return os.Getenv(key) }

func runVersion(_ context.Context, e *env, _ []string) error {
	fmt.Fprintf(e.stdout, "fastworks %s\n", Version)
	return nil
}

func runLogin(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "login")
	email := fs.String("email", getenv("FASTWORK_EMAIL"), "account email or username")
	password := fs.String("password", getenv("FASTWORK_PASSWORD"), "account password (prefer --password-stdin)")
	passwordStdin := fs.Bool("password-stdin", false, "read password from stdin")
	saveCreds := fs.Bool("save-credentials", false, "store credentials for unattended re-login (plain text on disk)")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks login [--email EMAIL] [--password-stdin] [--save-credentials]")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	if *passwordStdin {
		reader := bufio.NewReader(e.stdin)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("read password from stdin: %w", err)
		}
		*password = strings.TrimRight(line, "\r\n")
	}
	if *email == "" {
		value, err := prompt(e, "email: ")
		if err != nil {
			return err
		}
		*email = value
	}
	if *password == "" {
		value, err := promptSecret(e, "password: ")
		if err != nil {
			return err
		}
		*password = value
	}
	if *email == "" || *password == "" {
		return errors.New("email and password are required")
	}

	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	user, err := client.Login(ctx, *email, *password)
	if err != nil {
		return err
	}
	if *saveCreds {
		client.SaveCredentials(*email, *password)
		if err := client.Persist(); err != nil {
			return err
		}
	}

	sess := client.Session()
	if e.jsonOut {
		return writeJSON(e, map[string]any{
			"profile":          store.Profile(),
			"session_file":     store.Path(),
			"user":             user,
			"token_expires_at": sess.TokenExpiresAt,
		})
	}
	fmt.Fprintf(e.stdout, "logged in as %s (%s)\n", user.DisplayName, user.Email)
	fmt.Fprintf(e.stdout, "profile      %s\n", store.Profile())
	fmt.Fprintf(e.stdout, "session file %s\n", store.Path())
	fmt.Fprintf(e.stdout, "token expiry %s\n", formatExpiry(sess.TokenExpiresAt))
	if *saveCreds {
		fmt.Fprintf(e.stderr, "\nWarning: credentials are stored in plain text at %s (file mode 0600).\n", store.Path())
		fmt.Fprintln(e.stderr, "Anyone who can read that file, or a backup of it, can log in as you.")
		fmt.Fprintln(e.stderr, "Run `fastworks session forget-credentials` to remove them.")
	}
	return nil
}

func runWhoami(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "whoami")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	user, err := client.EnsureSession(ctx)
	if err != nil {
		return err
	}
	if err := client.Persist(); err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, user)
	}
	fmt.Fprintf(e.stdout, "profile      %s\n", store.Profile())
	fmt.Fprintf(e.stdout, "user id      %s\n", user.ID)
	fmt.Fprintf(e.stdout, "display name %s\n", user.DisplayName)
	fmt.Fprintf(e.stdout, "username     %s\n", user.Username)
	fmt.Fprintf(e.stdout, "email        %s\n", user.Email)
	fmt.Fprintf(e.stdout, "phone        %s\n", user.PhoneNumber)
	fmt.Fprintf(e.stdout, "status       %s\n", user.AccountStatus)
	fmt.Fprintf(e.stdout, "selling      %t\n", user.IsSelling)
	fmt.Fprintf(e.stdout, "verification %d\n", user.SellerVerificationStatus)
	return nil
}

func runSession(ctx context.Context, e *env, args []string) error {
	sub := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "show":
		return sessionShow(ctx, e, args)
	case "path":
		return sessionPath(e, args)
	case "token":
		return sessionToken(e, args)
	case "refresh":
		return sessionRefresh(ctx, e, args)
	case "clear":
		return runLogout(ctx, e, args)
	case "forget-credentials":
		return sessionForget(e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown session subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: show, path, token, refresh, clear, forget-credentials")
		return ErrUsage
	}
}

func sessionShow(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "session show")
	check := fs.Bool("check", false, "validate the token against the API")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	sess := client.Session()
	valid := sess.Valid(time.Now())

	var checkErr error
	if *check {
		if _, checkErr = client.CurrentUser(ctx); checkErr != nil {
			valid = false
		}
	}
	if e.jsonOut {
		payload := map[string]any{
			"profile":            store.Profile(),
			"session_file":       store.Path(),
			"user_id":            sess.UserID,
			"email":              sess.Email,
			"username":           sess.Username,
			"device_id":          sess.DeviceID,
			"token_expires_at":   sess.TokenExpiresAt,
			"token_valid":        valid,
			"cookies":            len(sess.Cookies),
			"credentials_stored": sess.Credentials != nil,
			"updated_at":         sess.UpdatedAt,
		}
		if checkErr != nil {
			payload["check_error"] = checkErr.Error()
		}
		return writeJSON(e, payload)
	}

	fmt.Fprintf(e.stdout, "profile        %s\n", store.Profile())
	fmt.Fprintf(e.stdout, "session file   %s\n", store.Path())
	if sess.AccessToken == "" {
		fmt.Fprintln(e.stdout, "state          no session (run `fastworks login`)")
		return nil
	}
	fmt.Fprintf(e.stdout, "user           %s <%s>\n", sess.Username, sess.Email)
	fmt.Fprintf(e.stdout, "user id        %s\n", sess.UserID)
	fmt.Fprintf(e.stdout, "token         %s\n", mask(sess.AccessToken))
	fmt.Fprintf(e.stdout, "token expiry   %s\n", formatExpiry(sess.TokenExpiresAt))
	fmt.Fprintf(e.stdout, "token valid    %t\n", valid)
	fmt.Fprintf(e.stdout, "cookies        %d\n", len(sess.Cookies))
	fmt.Fprintf(e.stdout, "credentials    %s\n", boolWord(sess.Credentials != nil, "stored", "not stored"))
	fmt.Fprintf(e.stdout, "device id      %s\n", sess.DeviceID)
	fmt.Fprintf(e.stdout, "updated at     %s\n", sess.UpdatedAt.Local().Format(time.RFC3339))
	if checkErr != nil {
		fmt.Fprintf(e.stdout, "check error    %v\n", checkErr)
	}
	return nil
}

func sessionPath(e *env, args []string) error {
	fs := newFlagSet(e, "session path")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	store, err := session.NewStore(e.profile)
	if err != nil {
		return err
	}
	fmt.Fprintln(e.stdout, store.Path())
	return nil
}

func sessionToken(e *env, args []string) error {
	fs := newFlagSet(e, "session token")
	reveal := fs.Bool("reveal", false, "print the full access token (secret)")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	token := client.AccessToken()
	if token == "" {
		return fastwork.ErrNoSession
	}
	if *reveal {
		fmt.Fprintln(e.stdout, token)
		return nil
	}
	fmt.Fprintln(e.stdout, mask(token))
	fmt.Fprintln(e.stderr, "pass --reveal to print the full token")
	return nil
}

func sessionRefresh(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "session refresh")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	user, err := client.Refresh(ctx)
	if err != nil {
		return err
	}
	sess := client.Session()
	if e.jsonOut {
		return writeJSON(e, map[string]any{
			"profile":          store.Profile(),
			"user":             user,
			"token_expires_at": sess.TokenExpiresAt,
		})
	}
	fmt.Fprintf(e.stdout, "refreshed session for %s, expires %s\n", user.Email, formatExpiry(sess.TokenExpiresAt))
	return nil
}

func sessionForget(e *env, args []string) error {
	fs := newFlagSet(e, "session forget-credentials")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	client.ForgetCredentials()
	if err := client.Persist(); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "stored credentials removed from %s\n", store.Path())
	return nil
}

func runLogout(_ context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "logout")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, store, err := e.newClient()
	if err != nil {
		return err
	}
	if err := client.Logout(); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "session cleared for profile %s (%s)\n", store.Profile(), store.Path())
	return nil
}

type repeatedFlag []string

func (r *repeatedFlag) String() string { return strings.Join(*r, ",") }

func (r *repeatedFlag) Set(value string) error {
	*r = append(*r, value)
	return nil
}

func runAPI(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "api")
	base := fs.String("base", "api", "base host: api, seller, auth")
	data := fs.String("data", "", "request body as JSON string")
	dataFile := fs.String("data-file", "", "request body read from file, - for stdin")
	noAuth := fs.Bool("no-auth", false, "omit the Authorization header")
	showHeaders := fs.Bool("include", false, "print response status and headers")
	var headers repeatedFlag
	var queries repeatedFlag
	fs.Var(&headers, "header", "extra header as name:value (repeatable)")
	fs.Var(&queries, "query", "query parameter as key=value (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks api [flags] <METHOD> <path|url>")
		fmt.Fprintln(e.stderr, "example: fastworks api GET /order/v2/orders --query limit=10")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	rest := fs.Args()
	if len(rest) < 2 {
		fs.Usage()
		return ErrUsage
	}
	method, target := strings.ToUpper(rest[0]), rest[1]

	client, _, err := e.newClient()
	if err != nil {
		return err
	}
	cfg := client.Config()
	var baseURL string
	switch strings.ToLower(*base) {
	case "api":
		baseURL = cfg.APIBase
	case "seller":
		baseURL = cfg.SellerBase
	case "auth":
		baseURL = cfg.AuthBase
	default:
		return fmt.Errorf("unknown base %q: use api, seller, or auth", *base)
	}

	var body any
	switch {
	case *dataFile == "-":
		raw, err := readAll(e.stdin)
		if err != nil {
			return fmt.Errorf("read body from stdin: %w", err)
		}
		body = json.RawMessage(raw)
	case *dataFile != "":
		raw, err := os.ReadFile(*dataFile)
		if err != nil {
			return fmt.Errorf("read body file: %w", err)
		}
		body = json.RawMessage(raw)
	case *data != "":
		body = json.RawMessage(*data)
	}

	query := url.Values{}
	for _, item := range queries {
		key, value, found := strings.Cut(item, "=")
		if !found {
			return fmt.Errorf("invalid --query %q: expected key=value", item)
		}
		query.Add(key, value)
	}
	headerMap := map[string]string{}
	for _, item := range headers {
		key, value, found := strings.Cut(item, ":")
		if !found {
			return fmt.Errorf("invalid --header %q: expected name:value", item)
		}
		headerMap[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}

	resp, reqErr := client.Do(ctx, fastwork.Request{
		Method:  method,
		URL:     target,
		Base:    baseURL,
		Query:   query,
		Body:    body,
		Headers: headerMap,
		NoAuth:  *noAuth,
	})
	if err := client.Persist(); err != nil {
		fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
	}
	if resp != nil {
		if *showHeaders {
			fmt.Fprintf(e.stdout, "%s %s -> %d\n", resp.Method, resp.URL, resp.StatusCode)
			for key, values := range resp.Header {
				for _, value := range values {
					fmt.Fprintf(e.stdout, "%s: %s\n", key, value)
				}
			}
			fmt.Fprintln(e.stdout)
		}
		printBody(e, resp.Body)
	}
	if reqErr != nil {
		return reqErr
	}
	return nil
}

func printBody(e *env, body []byte) {
	if len(body) == 0 {
		return
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil {
		fmt.Fprintln(e.stdout, pretty.String())
		return
	}
	fmt.Fprintln(e.stdout, string(body))
}

func writeJSON(e *env, payload any) error {
	enc := json.NewEncoder(e.stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

func prompt(e *env, label string) (string, error) {
	fmt.Fprint(e.stderr, label)
	reader := bufio.NewReader(e.stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return "", fmt.Errorf("read input: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func promptSecret(e *env, label string) (string, error) {
	file, ok := e.stdin.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return prompt(e, label)
	}
	fmt.Fprint(e.stderr, label)
	raw, err := term.ReadPassword(int(file.Fd()))
	fmt.Fprintln(e.stderr)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func readAll(r interface{ Read([]byte) (int, error) }) ([]byte, error) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(bufio.NewReader(r)); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func usageOrHelp(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}

func mask(secret string) string {
	if len(secret) <= 12 {
		return strings.Repeat("*", len(secret))
	}
	return secret[:6] + "…" + secret[len(secret)-4:] + fmt.Sprintf(" (%d chars)", len(secret))
}

func formatExpiry(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	remaining := time.Until(t).Round(time.Minute)
	if remaining <= 0 {
		return fmt.Sprintf("%s (expired)", t.Local().Format(time.RFC3339))
	}
	return fmt.Sprintf("%s (in %s)", t.Local().Format(time.RFC3339), remaining)
}

func boolWord(v bool, yes, no string) string {
	if v {
		return yes
	}
	return no
}
