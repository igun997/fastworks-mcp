package cliapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/igun997/fastworks-mcp/internal/fastwork"
)

func runService(ctx context.Context, e *env, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return serviceList(ctx, e, args)
	case "get":
		return serviceGet(ctx, e, args)
	case "create":
		return serviceCreate(ctx, e, args)
	case "update":
		return serviceUpdate(ctx, e, args)
	case "submit":
		return serviceSubmit(ctx, e, args)
	case "visible":
		return serviceVisible(ctx, e, args)
	case "delete":
		return serviceDelete(ctx, e, args)
	case "auto-message":
		return serviceAutoMessage(ctx, e, args)
	case "upload":
		return serviceUpload(ctx, e, args)
	case "categories":
		return serviceCategories(ctx, e, args)
	case "schema":
		return serviceSchema(e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown service subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: list, get, create, update, submit, visible, delete, auto-message, upload, categories, schema")
		return ErrUsage
	}
}

func (e *env) authedClient(ctx context.Context) (*fastwork.Client, error) {
	client, _, err := e.newClient()
	if err != nil {
		return nil, err
	}
	if _, err := client.EnsureSession(ctx); err != nil {
		return nil, err
	}
	return client, nil
}

func serviceList(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service list")
	raw := fs.Bool("raw", false, "print the products.listByUser payload instead of the summary")
	withLive := fs.Bool("with-live", true, "include live snapshots in --raw output")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	if *raw {
		data, err := client.ListProducts(ctx, *withLive)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	}
	return runServices(ctx, e, nil)
}

func serviceGet(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service get")
	id := fs.String("id", "", "product id")
	section := fs.String("section", "basic", "basic, packages, media, metadata, or detail")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	parsed, err := fastwork.ParseProductSection(*section)
	if err != nil {
		return err
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	data, err := client.ProductSection(ctx, *id, parsed)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func serviceCreate(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service create")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	data, err := client.CreateProductDraft(ctx)
	if err != nil {
		return err
	}
	printBody(e, data)
	fmt.Fprintln(e.stderr, "draft created; it uses one product slot until submitted or deleted")
	return nil
}

func serviceUpdate(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service update")
	id := fs.String("id", "", "product id (injected as product_id when missing from the payload)")
	data := fs.String("data", "", "update payload as JSON")
	file := fs.String("file", "", "read the update payload from a file, - for stdin")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks service update --id PRODUCT_ID --file payload.json")
		fmt.Fprintln(e.stderr, "tip: start from `fastworks service get --id ID --section basic`")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	rawPayload, err := readPayload(e, *data, *file)
	if err != nil {
		return err
	}
	if len(rawPayload) == 0 {
		fs.Usage()
		return ErrUsage
	}
	payload := map[string]any{}
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return fmt.Errorf("parse update payload: %w", err)
	}
	if *id != "" {
		payload["product_id"] = *id
	}

	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	result, err := client.UpdateProduct(ctx, payload)
	if err != nil {
		return err
	}
	printBody(e, result)
	return nil
}

func serviceSubmit(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service submit")
	id := fs.String("id", "", "product id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	data, err := client.SubmitProduct(ctx, *id)
	if err != nil {
		return err
	}
	printBody(e, data)
	fmt.Fprintln(e.stderr, "submitted for review")
	return nil
}

func serviceVisible(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service visible")
	id := fs.String("id", "", "product id")
	show := fs.Bool("show", true, "true shows the service in search, false hides it")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	if err := client.SetProductVisible(ctx, *id, *show); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "service %s show=%t\n", *id, *show)
	return nil
}

func serviceDelete(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service delete")
	id := fs.String("id", "", "product id")
	yes := fs.Bool("yes", false, "confirm permanent removal")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	if *id == "" {
		fmt.Fprintln(e.stderr, "usage: fastworks service delete --id PRODUCT_ID --yes")
		return ErrUsage
	}
	if !*yes {
		fmt.Fprintf(e.stderr, "This permanently removes service %s from your account, including its live listing.\n", *id)
		fmt.Fprintln(e.stderr, "It cannot be undone through the API. Re-run with --yes to proceed.")
		return ErrUsage
	}

	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	if err := client.RemoveProduct(ctx, *id); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "service %s removed\n", *id)
	return nil
}

func serviceAutoMessage(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service auto-message")
	id := fs.String("id", "", "product id")
	message := fs.String("message", "", "auto reply text")
	enable := fs.Bool("enable", true, "enable the auto reply")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	if err := client.UpdateAutoMessage(ctx, *id, *message, *enable); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "auto message updated for %s (enabled=%t)\n", *id, *enable)
	return nil
}

func serviceUpload(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service upload")
	id := fs.String("id", "", "product id")
	file := fs.String("file", "", "local image or video path")
	name := fs.String("name", "", "file name sent to Fastwork (defaults to the base name)")
	contentType := fs.String("content-type", "", "override the content type")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks service upload --id PRODUCT_ID --file cover.jpg")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if *id == "" || *file == "" {
		fs.Usage()
		return ErrUsage
	}

	payload, err := os.ReadFile(*file)
	if err != nil {
		return fmt.Errorf("read upload file: %w", err)
	}
	fileName := *name
	if fileName == "" {
		fileName = filepath.Base(*file)
	}

	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	result, err := client.UploadProductMedia(ctx, *id, fileName, *contentType, payload)
	if err != nil {
		return err
	}
	printBody(e, result)
	fmt.Fprintln(e.stderr, "media uploaded; add the returned url to the product images with `service update`")
	return nil
}

func serviceCategories(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "service categories")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.authedClient(ctx)
	if err != nil {
		return err
	}
	data, err := client.Categories(ctx)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func serviceSchema(e *env, args []string) error {
	fs := newFlagSet(e, "service schema")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if e.jsonOut {
		return writeJSON(e, fastwork.ProductSchema())
	}

	fmt.Fprint(e.stdout, "POST /v1/products.update accepts a partial patch; product_id is always required.\n\n")
	fmt.Fprintf(e.stdout, "%-24s %-10s %-38s %s\n", "FIELD", "SECTION", "TYPE", "NOTES")
	for _, spec := range fastwork.ProductFieldSpecs() {
		required := ""
		if spec.Required {
			required = " (required to submit)"
		}
		fmt.Fprintf(e.stdout, "%-24s %-10s %-38s %s%s\n", spec.Name, spec.Section, spec.Type, spec.Notes, required)
	}

	fmt.Fprintln(e.stdout, "\nlimits:")
	limits := fastwork.ProductLimits()
	for _, key := range []string{
		"title_max_chars", "description_min_chars", "description_max_chars", "caption_max_chars",
		"tags_max_items", "tag_max_chars", "album_max_images", "image_max_bytes", "image_max_pixels",
		"auto_message_max_chars", "base_price_minimum_note",
	} {
		fmt.Fprintf(e.stdout, "  %-24s %v\n", key, limits[key])
	}

	fmt.Fprintln(e.stdout, "\nworkflow:")
	for i, step := range fastwork.ProductWorkflow() {
		fmt.Fprintf(e.stdout, "  %d. %s\n", i+1, step)
	}
	return nil
}

func readPayload(e *env, inline, file string) ([]byte, error) {
	switch {
	case file == "-":
		return readAll(e.stdin)
	case file != "":
		return os.ReadFile(file)
	case inline != "":
		return []byte(inline), nil
	}
	return nil, nil
}
