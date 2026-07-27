package cliapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/igun997/fastworks-mcp/internal/chat"
	"github.com/igun997/fastworks-mcp/internal/jobboard"
	"github.com/igun997/fastworks-mcp/internal/rewards"
)

func (e *env) newJobboard(ctx context.Context) (*jobboard.Client, error) {
	client, err := e.authedClient(ctx)
	if err != nil {
		return nil, err
	}
	cfg := jobboard.DefaultConfig()
	cfg.UserAgent = client.Config().UserAgent
	return jobboard.New(cfg, client)
}

func runJobboard(ctx context.Context, e *env, args []string) error {
	sub := "jobs"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "jobs":
		return jobboardJobs(ctx, e, args)
	case "job":
		return jobboardJob(ctx, e, args)
	case "offers":
		return jobboardJobOffers(ctx, e, args)
	case "bid":
		return jobboardBid(ctx, e, args)
	case "my-bids":
		return jobboardMyBids(ctx, e, args)
	case "withdraw":
		return jobboardWithdraw(ctx, e, args)
	case "quota":
		return jobboardQuota(ctx, e, args)
	case "tags":
		return jobboardTags(ctx, e, args)
	case "schema":
		return jobboardSchema(e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown jobboard subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: jobs, job, offers, bid, my-bids, withdraw, quota, tags, schema")
		return ErrUsage
	}
}

func jobboardJobs(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard jobs")
	page := fs.Int("page", 1, "page number")
	limit := fs.Int("limit", 20, "jobs per page")
	tag := fs.String("tag", "", "tag id filter")
	search := fs.String("search", "", "match title or description locally across pages")
	kind := fs.String("kind", "standard", "job kind: standard or enterprise")
	open := fs.Bool("open", false, "hide jobs you already bid on")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	list, err := client.ListJobs(ctx, jobboard.ListJobsOptions{
		Page:     *page,
		PageSize: *limit,
		TagID:    *tag,
		Search:   *search,
		Kind:     *kind,
	})
	if err != nil {
		return err
	}

	jobs := list.Data
	if *open {
		filtered := jobs[:0:0]
		for _, job := range jobs {
			if !job.AlreadyOffered && !job.IsOwner {
				filtered = append(filtered, job)
			}
		}
		jobs = filtered
	}
	if e.jsonOut {
		return writeJSON(e, map[string]any{"jobs": jobs, "meta": list.Meta})
	}

	fmt.Fprintf(e.stdout, "page %d/%d  %d job(s) total\n\n", list.Meta.CurrentPage, maxInt(list.Meta.TotalPages, 1), list.Meta.TotalCount)
	for _, job := range jobs {
		flags := []string{}
		if job.AlreadyOffered {
			flags = append(flags, "bid-sent")
		}
		if job.IsOwner {
			flags = append(flags, "yours")
		}
		if job.IsFastworkPick {
			flags = append(flags, "pick")
		}
		if job.RequireEnglish {
			flags = append(flags, "english")
		}
		mark := ""
		if len(flags) > 0 {
			mark = "  [" + strings.Join(flags, ",") + "]"
		}
		fmt.Fprintf(e.stdout, "%s\n  %-18s Rp%-12s bids=%-4d deadline=%s%s\n  %s\n",
			job.Title, job.Tag.Name, job.Budget.String(), job.FreelanceOffers, job.DeadlineAt, mark, job.ID)
	}
	return nil
}

func jobboardJob(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard job")
	id := fs.String("id", "", "job id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	data, err := client.Job(ctx, *id)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func jobboardJobOffers(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard offers")
	id := fs.String("id", "", "job id")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *id == "" && len(rest) > 0 {
		*id = rest[0]
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	data, err := client.JobOffers(ctx, *id)
	if err != nil {
		return err
	}
	printBody(e, data)
	return nil
}

func jobboardBid(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard bid")
	jobID := fs.String("job", "", "job id")
	product := fs.String("product", "", "your service id to attach")
	description := fs.String("description", "", "pitch text, 100 to 2000 characters")
	descFile := fs.String("description-file", "", "read the pitch from a file, - for stdin")
	budget := fs.Float64("budget", 0, "your price in IDR")
	days := fs.Int("days", 0, "delivery time in days")
	briefURL := fs.String("brief-url", "", "portfolio or proposal link")
	var files repeatedFlag
	fs.Var(&files, "file", "local attachment to upload (repeatable)")
	dryRun := fs.Bool("dry-run", false, "validate and print the payload without sending")
	fs.Usage = func() {
		fmt.Fprintln(e.stderr, "usage: fastworks jobboard bid --job JOB_ID --product SERVICE_ID \\")
		fmt.Fprintln(e.stderr, "         --description-file pitch.txt --budget 500000 --days 7 --brief-url https://…")
		fmt.Fprintln(e.stderr, "sends a real bid to the job owner and uses one bid from your quota")
		fs.PrintDefaults()
	}
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}

	pitch := *description
	if *descFile != "" {
		raw, err := readPayload(e, "", *descFile)
		if err != nil {
			return err
		}
		pitch = strings.TrimSpace(string(raw))
	}
	if *jobID == "" || pitch == "" {
		fs.Usage()
		return ErrUsage
	}

	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}

	offer := jobboard.Offer{
		ProductID:   *product,
		Description: pitch,
		Budget:      *budget,
		WorkingDays: *days,
		BriefURL:    *briefURL,
	}
	for _, path := range files {
		payload, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", path, err)
		}
		name := filepath.Base(path)
		if *dryRun {
			offer.BriefFiles = append(offer.BriefFiles, jobboard.BriefFile{URL: "<upload of " + name + ">"})
			continue
		}
		brief, err := client.UploadBrief(ctx, *jobID, name, chat.ContentTypeFor(name), payload)
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stderr, "uploaded %s\n", name)
		offer.BriefFiles = append(offer.BriefFiles, *brief)
	}

	if err := offer.Validate(); err != nil {
		return err
	}
	if *dryRun {
		return writeJSON(e, map[string]any{"job_id": *jobID, "job_freelance_offer": offer})
	}

	data, err := client.CreateOffer(ctx, *jobID, offer)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		printBody(e, data)
	}
	fmt.Fprintf(e.stdout, "bid sent on job %s\n", *jobID)
	return nil
}

func jobboardMyBids(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard my-bids")
	page := fs.Int("page", 1, "page number")
	limit := fs.Int("limit", 20, "bids per page")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	data, meta, err := client.MyOffers(ctx, *page, *limit)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, map[string]any{"bids": json.RawMessage(data), "meta": meta})
	}
	printBody(e, data)
	fmt.Fprintf(e.stdout, "\n%d bid(s) total\n", meta.TotalCount)
	return nil
}

func jobboardWithdraw(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard withdraw")
	offerID := fs.String("offer", "", "bid id")
	yes := fs.Bool("yes", false, "confirm withdrawal")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *offerID == "" && len(rest) > 0 {
		*offerID = rest[0]
	}
	if *offerID == "" {
		fmt.Fprintln(e.stderr, "usage: fastworks jobboard withdraw --offer BID_ID --yes")
		return ErrUsage
	}
	if !*yes {
		fmt.Fprintf(e.stderr, "This deletes bid %s. The job owner loses your proposal and it cannot be restored.\n", *offerID)
		fmt.Fprintln(e.stderr, "Re-run with --yes to proceed.")
		return ErrUsage
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	if err := client.DeleteOffer(ctx, *offerID); err != nil {
		return err
	}
	fmt.Fprintf(e.stdout, "bid %s withdrawn\n", *offerID)
	return nil
}

func jobboardQuota(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard quota")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	quota, err := client.Quota(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, quota)
	}
	fmt.Fprintf(e.stdout, "bids   %d/%d used (quota reached: %t)\n", quota.FreelanceOffers.Current, quota.FreelanceOffers.Max, quota.FreelanceOffers.Reached)
	fmt.Fprintf(e.stdout, "posts  %d/%d used (quota reached: %t)\n", quota.Jobs.Current, quota.Jobs.Max, quota.Jobs.Reached)
	return nil
}

func jobboardTags(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "jobboard tags")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, err := e.newJobboard(ctx)
	if err != nil {
		return err
	}
	tags, err := client.Tags(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, tags)
	}
	for _, tag := range tags {
		fmt.Fprintf(e.stdout, "%s  %s\n", tag.ID, tag.Name)
	}
	return nil
}

func jobboardSchema(e *env, args []string) error {
	fs := newFlagSet(e, "jobboard schema")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	return writeJSON(e, jobboard.BidSchema())
}

func (e *env) newRewards(ctx context.Context) (*rewards.Client, string, error) {
	client, err := e.authedClient(ctx)
	if err != nil {
		return nil, "", err
	}
	cfg := rewards.DefaultConfig()
	cfg.UserAgent = client.Config().UserAgent
	rewardsClient, err := rewards.New(cfg, client)
	if err != nil {
		return nil, "", err
	}
	return rewardsClient, client.UserID(), nil
}

func runRewards(ctx context.Context, e *env, args []string) error {
	sub := "points"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "points":
		return rewardsPoints(ctx, e, args)
	case "missions":
		return rewardsMissions(ctx, e, args)
	case "claim":
		return rewardsClaim(ctx, e, args)
	case "history":
		return rewardsHistory(ctx, e, args)
	case "catalog":
		return rewardsCatalog(ctx, e, args)
	case "redeem":
		return rewardsRedeem(ctx, e, args)
	default:
		fmt.Fprintf(e.stderr, "unknown rewards subcommand %q\n", sub)
		fmt.Fprintln(e.stderr, "available: points, missions, claim, history, catalog, redeem")
		return ErrUsage
	}
}

func rewardsPoints(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards points")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}
	points, err := client.Points(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, points)
	}
	fmt.Fprintf(e.stdout, "points          %d\n", points.Points)
	fmt.Fprintf(e.stdout, "value           Rp%d\n", points.PointsValue)
	fmt.Fprintf(e.stdout, "expiring soon   %d (%s)\n", points.ExpiringPoints, points.ExpiringPointsDate)
	return nil
}

func rewardsMissions(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards missions")
	openOnly := fs.Bool("open", false, "only missions not claimed yet")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}
	missions, err := client.Missions(ctx)
	if err != nil {
		return err
	}
	if *openOnly {
		filtered := missions[:0:0]
		for _, mission := range missions {
			if mission.Active && !mission.Claimed() {
				filtered = append(filtered, mission)
			}
		}
		missions = filtered
	}
	if e.jsonOut {
		return writeJSON(e, missions)
	}
	for _, mission := range missions {
		state := "open"
		if mission.Claimed() {
			state = "claimed"
		} else if !mission.Active {
			state = "inactive"
		}
		fmt.Fprintf(e.stdout, "%s  %-8s %-22s %2d pts  %s\n", mission.ID, state, mission.Type, mission.Points, mission.Name)
	}
	return nil
}

func rewardsClaim(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards claim")
	mission := fs.String("mission", "", "mission id; omit to try every open mission")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *mission == "" && len(rest) > 0 {
		*mission = rest[0]
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}

	if *mission != "" {
		data, err := client.ClaimMission(ctx, *mission)
		if err != nil {
			return err
		}
		if len(data) > 0 {
			printBody(e, data)
		}
		fmt.Fprintf(e.stdout, "claimed mission %s\n", *mission)
		return nil
	}

	results, err := client.ClaimAll(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, results)
	}
	claimed := 0
	for _, result := range results {
		if result.Claimed {
			claimed++
			fmt.Fprintf(e.stdout, "claimed  %2d pts  %s\n", result.Points, result.Name)
			continue
		}
		fmt.Fprintf(e.stdout, "skipped          %s  (%s)\n", result.Name, result.Reason)
	}
	fmt.Fprintf(e.stdout, "\n%d mission(s) claimed\n", claimed)
	return nil
}

func rewardsHistory(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards history")
	page := fs.Int("page", 1, "page number")
	limit := fs.Int("limit", 20, "entries per page")
	burn := fs.Bool("burn", false, "show redemptions instead of earnings")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}
	var entries []rewards.HistoryEntry
	if *burn {
		entries, err = client.BurnHistory(ctx, *page, *limit)
	} else {
		entries, err = client.EarnHistory(ctx, *page, *limit)
	}
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, entries)
	}
	for _, entry := range entries {
		fmt.Fprintf(e.stdout, "%s  %+4d  %-6s %s\n", entry.InsertedAt, entry.Points, entry.TransactionType, entry.Name)
	}
	fmt.Fprintf(e.stdout, "\n%d entry(ies)\n", len(entries))
	return nil
}

func rewardsCatalog(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards catalog")
	affordable := fs.Bool("affordable", false, "only rewards you can afford now")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}
	catalog, err := client.Rewards(ctx)
	if err != nil {
		return err
	}
	balance := -1
	if *affordable {
		points, err := client.Points(ctx)
		if err != nil {
			return err
		}
		balance = points.Points
	}
	if e.jsonOut {
		return writeJSON(e, catalog)
	}
	for _, reward := range catalog {
		if balance >= 0 && reward.Points > balance {
			continue
		}
		fmt.Fprintf(e.stdout, "%s  %4d pts  %-8s %s\n", reward.ID, reward.Points, reward.Type, reward.Name)
	}
	return nil
}

func rewardsRedeem(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "rewards redeem")
	reward := fs.String("reward", "", "reward id")
	yes := fs.Bool("yes", false, "confirm spending points")
	if err := parseFlags(fs, args); err != nil {
		return usageOrHelp(err)
	}
	if rest := fs.Args(); *reward == "" && len(rest) > 0 {
		*reward = rest[0]
	}
	if *reward == "" {
		fmt.Fprintln(e.stderr, "usage: fastworks rewards redeem --reward REWARD_ID --yes")
		return ErrUsage
	}
	if !*yes {
		fmt.Fprintf(e.stderr, "This spends points on reward %s. Points are deducted immediately and cannot be refunded.\n", *reward)
		fmt.Fprintln(e.stderr, "Re-run with --yes to proceed.")
		return ErrUsage
	}
	client, _, err := e.newRewards(ctx)
	if err != nil {
		return err
	}
	data, err := client.Redeem(ctx, *reward)
	if err != nil {
		return err
	}
	if len(data) > 0 {
		printBody(e, data)
	}
	fmt.Fprintf(e.stdout, "redeemed reward %s\n", *reward)
	return nil
}
