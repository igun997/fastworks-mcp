package cliapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/igun997/fastworks-mcp/internal/chat"
)

func runOrder(ctx context.Context, e *env, args []string) error {
	sub := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return orderList(ctx, e, args)
	case "get":
		return orderGet(ctx, e, args)
	case "works":
		return orderWorks(ctx, e, args)
	case "submit-work":
		return orderSubmitWork(ctx, e, args)
	case "quotation":
		return orderQuotation(ctx, e, args)
	case "templates":
		return orderTemplates(ctx, e, args)
	case "milestones":
		return orderMilestones(ctx, e, args)
	case "review":
		return orderReview(ctx, e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown order subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: list, get, works, submit-work, quotation, templates, milestones, review")
		return ErrUsage
	}
}

func orderList(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order list")
	counterparty := fs.String("buyer", "", "list orders shared with this buyer user id")
	filters := fs.String("filters", "", "extra filters for orders.list as JSON")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}

	if *counterparty != "" {
		data, err := bff.OrdersForCounterparty(ctx, *counterparty)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	}
	payload := map[string]any{}
	if *filters != "" {
		if err := json.Unmarshal([]byte(*filters), &payload); err != nil {
			return fmt.Errorf("parse --filters: %w", err)
		}
	}
	data, err := bff.Orders(ctx, payload)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func orderGet(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order get")
	orderID := fs.String("order", "", "order id")
	code := fs.String("code", "", "order code, e.g. SOD105EI")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *orderID == "" && *code == "" && len(rest) > 0 {
		*code = rest[0]
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	data, err := bff.Order(ctx, chat.OrderRef{OrderID: *orderID, OrderCode: *code})
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func orderWorks(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order works")
	orderID := fs.String("order", "", "order id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *orderID == "" && len(rest) > 0 {
		*orderID = rest[0]
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	data, err := bff.SubmittedWorks(ctx, *orderID)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func orderSubmitWork(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order submit-work")
	code := fs.String("code", "", "order code, e.g. SOD105EI")
	room := fs.String("room", "", "chat room id used to store uploaded files")
	var uploads repeatedFlag
	var links repeatedFlag
	fs.Var(&uploads, "file", "local file to upload and attach (repeatable)")
	fs.Var(&links, "link", "link to attach, e.g. a Drive or Figma URL (repeatable)")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks order submit-work --code ORDER_CODE --room ROOM_ID --file build.zip --link https://…")
		fmt.Fprintln(e.stderr, "sends progress or final deliverables to the buyer for approval")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if *code == "" || (len(uploads) == 0 && len(links) == 0) {
		fs.Usage()
		return ErrUsage
	}
	if len(uploads) > 0 && *room == "" {
		return fmt.Errorf("--room is required when attaching files (uploads are stored per chat room)")
	}

	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}

	files := make([]chat.WorkFile, 0, len(uploads)+len(links))
	for _, link := range links {
		files = append(files, chat.WorkFile{URL: link})
	}
	for _, path := range uploads {
		payload, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		name := filepath.Base(path)
		contentType := chat.ContentTypeFor(name)
		upload, err := bff.UploadFile(ctx, *room, name, contentType, payload)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stderr, "uploaded %s (%s)\n", name, chat.SizeString(len(payload)))
		files = append(files, chat.WorkFile{
			URL:      upload.FileObjectKey,
			FileName: name,
			FileType: contentType,
			Size:     len(payload),
		})
	}

	data, err := bff.SubmitWork(ctx, *code, files)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		printBody(e, data)
	}
	fmt.Fprintf(e.stdout, "submitted %d deliverable(s) for order %s\n", len(files), *code)
	return nil
}

func orderQuotation(ctx context.Context, e *env, args []string) error {
	action := "show"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}

	fs := newFlagSet(e, "order quotation "+action)
	orderID := fs.String("order", "", "order id")
	product := fs.String("product", "", "product id, to open an inquiry first")
	buyer := fs.String("buyer", "", "buyer user id, used with --product")
	data := fs.String("data", "", "quotation payload as JSON")
	file := fs.String("file", "", "read the quotation payload from a file, - for stdin")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks order quotation show|create|cancel [flags]")
		fmt.Fprintln(e.stderr, "  show   --order ID           read the order with its current quotation")
		fmt.Fprintln(e.stderr, "  create --order ID --file q.json")
		fmt.Fprintln(e.stderr, "         --product ID --buyer ID --file q.json   opens an inquiry first")
		fmt.Fprintln(e.stderr, "  cancel --order ID           withdraw the current quotation")
		fmt.Fprintln(e.stderr, "\npayload shape: {\"hiring_type\":\"individual\",\"type\":\"SINGLE\",\"wht_deducted\":false,\"quotations\":[{…}]}")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}

	switch action {
	case "show":
		if *orderID == "" {
			fs.Usage()
			return ErrUsage
		}
		out, err := bff.Order(ctx, chat.OrderRef{OrderID: *orderID})
		if err != nil {
			return err
		}
		printBody(e, out)
		return nil

	case "cancel":
		if *orderID == "" {
			fs.Usage()
			return ErrUsage
		}
		out, err := bff.CancelQuotation(ctx, *orderID)
		if err != nil {
			return err
		}
		if len(out) > 0 {
			printBody(e, out)
		}
		fmt.Fprintf(e.stdout, "quotation cancelled for order %s\n", *orderID)
		return nil

	case "create":
		raw, err := readPayload(e, *data, *file)
		if err != nil {
			return err
		}
		if len(raw) == 0 {
			fs.Usage()
			return ErrUsage
		}
		var payload chat.QuotationPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return fmt.Errorf("parse quotation payload: %w", err)
		}

		target := *orderID
		if target == "" {
			if *product == "" || *buyer == "" {
				return fmt.Errorf("provide --order, or --product with --buyer to open an inquiry")
			}
			inquiry, err := bff.CreateInquiry(ctx, *product, *buyer, "")
			if err != nil {
				return err
			}
			var created struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(inquiry, &created); err != nil || created.ID == "" {
				printBody(e, inquiry)
				return fmt.Errorf("inquiry response had no order id")
			}
			target = created.ID
			fmt.Fprintf(e.stderr, "opened inquiry %s\n", target)
		}

		out, err := bff.CreateQuotation(ctx, target, payload)
		if err != nil {
			return err
		}
		if len(out) > 0 {
			printBody(e, out)
		}
		fmt.Fprintf(e.stdout, "quotation sent for order %s\n", target)
		return nil

	default:
		fs.Usage()
		return ErrUsage
	}
}

func orderTemplates(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order templates")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	data, err := bff.QuotationTemplates(ctx)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func orderMilestones(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order milestones")
	master := fs.String("master", "", "master order id")
	orderID := fs.String("order", "", "milestone order id, for a single milestone detail")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	if *orderID != "" {
		data, err := bff.MilestoneDetail(ctx, *orderID)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	}
	if *master == "" {
		fmt.Fprintln(e.stderr, "usage: fastworks order milestones --master ORDER_ID | --order MILESTONE_ORDER_ID")
		return ErrUsage
	}
	data, err := bff.MilestoneQuotations(ctx, *master)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func orderReview(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "order review")
	orderID := fs.String("order", "", "order id")
	rating := fs.Int("rating", 0, "buyer rating, 1 to 5")
	comment := fs.String("comment", "", "review comment")
	nps := fs.Int("nps", 0, "net promoter score, 0 to 10")
	npsComment := fs.String("nps-comment", "", "comment for the NPS answer")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks order review --order ID --rating 5 --comment \"Clear brief, fast replies\"")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if *orderID == "" || *rating <= 0 {
		fs.Usage()
		return ErrUsage
	}

	_, bff, err := e.newChatBFF(ctx)
	if err != nil {
		return err
	}
	review := chat.BuyerReview{Rating: *rating, NPSScore: *nps}
	if *comment != "" {
		review.Description = comment
	}
	if *npsComment != "" {
		review.NPSComment = npsComment
	}
	data, err := bff.ReviewBuyer(ctx, *orderID, review)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		printBody(e, data)
	}
	fmt.Fprintf(e.stdout, "review submitted for order %s\n", *orderID)
	return nil
}
