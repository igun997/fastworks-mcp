package cliapp

import (
	"context"
	"fmt"
	"time"
)

func runPresence(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "presence")
	every := fs.Duration("every", 0, "keep sending presence on this interval (e.g. 10m); 0 sends once")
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

	send := func() error {
		if err := client.Presence(ctx, ""); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "%s presence sent\n", time.Now().Format(time.RFC3339))
		return nil
	}
	if err := send(); err != nil {
		return err
	}
	if err := client.Persist(); err != nil {
		fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
	}
	if *every <= 0 {
		return nil
	}

	ticker := time.NewTicker(*every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := send(); err != nil {
				fmt.Fprintf(e.stderr, "presence failed: %v\n", err)
			}
		}
	}
}

func runWithdrawals(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "withdrawals")
	month := fs.Int("month", 0, "month 1-12 (default current)")
	year := fs.Int("year", 0, "year (default current)")
	detail := fs.String("detail", "", "print line items for a withdrawal id")
	balance := fs.Bool("balance", false, "show wallet balance and payout accounts")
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
	defer func() {
		if err := client.Persist(); err != nil {
			fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
		}
	}()

	if *detail != "" {
		data, err := client.WithdrawalDetails(ctx, *detail)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	}

	if *balance {
		wallet, err := client.Wallet(ctx)
		if err != nil {
			return err
		}
		if e.jsonOut {
			return writeJSON(e, wallet)
		}
		fmt.Fprintf(e.stdout, "credits            %s\n", wallet.Credits)
		fmt.Fprintf(e.stdout, "pending withdrawal %s\n", wallet.PendingWithdrawalCredits)
		for _, acct := range wallet.BankAccounts {
			fmt.Fprintf(e.stdout, "bank               %s %s (%s)\n", acct.BankName, acct.BankFullName, acct.Status)
		}
		return nil
	}

	list, err := client.Withdrawals(ctx, *month, *year)
	if err != nil {
		return err
	}
	if e.jsonOut {
		return writeJSON(e, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(e.stdout, "no withdrawals for that period")
		return nil
	}
	for _, w := range list {
		state := "pending"
		if w.Approved {
			state = "approved"
		}
		fmt.Fprintf(e.stdout, "%s  %-10s %-8s requested=%s received=%s  %s\n",
			w.CreatedAt, w.WithdrawalCode, state, w.RequestedAmount, w.ReceivedAmount, w.BankName)
	}
	fmt.Fprintf(e.stdout, "\n%d withdrawal(s)\n", len(list))
	return nil
}

func runStats(ctx context.Context, e *env, args []string) error {
	fs := newFlagSet(e, "stats")
	product := fs.String("product", "", "product id for per-product stats")
	monthly := fs.Bool("monthly", false, "show monthly income series")
	products := fs.Bool("products", false, "show aggregated product performance")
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
	defer func() {
		if err := client.Persist(); err != nil {
			fmt.Fprintf(e.stderr, "warning: persist session: %v\n", err)
		}
	}()

	switch {
	case *product != "":
		data, err := client.ProductStats(ctx, *product)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	case *products:
		data, err := client.ProductMonthlyOverview(ctx)
		if err != nil {
			return err
		}
		printBody(e, data)
		return nil
	case *monthly:
		series, err := client.MonthlyIncome(ctx)
		if err != nil {
			return err
		}
		if e.jsonOut {
			return writeJSON(e, series)
		}
		for _, point := range series {
			fmt.Fprintf(e.stdout, "%s  orders=%s earned=%s\n", point.Date, point.CompletedOrders, point.SellerEarnAmount)
		}
		return nil
	}

	stats, err := client.BehaviorStats(ctx)
	if err != nil {
		return err
	}
	if e.jsonOut {
		printBody(e, stats.Raw)
		return nil
	}
	fmt.Fprintf(e.stdout, "seller        %s\n", stats.DisplayName)
	fmt.Fprintf(e.stdout, "rating        %.2f\n", stats.Rating)
	fmt.Fprintf(e.stdout, "response time %.0f\n", stats.ResponseTime)
	fmt.Fprintln(e.stdout, "check-ins:")
	for _, day := range stats.WeeklyOnlineStats {
		mark := "-"
		if day.CheckedIn != nil && *day.CheckedIn {
			mark = "x"
		}
		today := ""
		if day.IsToday {
			today = "  <- today"
		}
		fmt.Fprintf(e.stdout, "  [%s] %s%s\n", mark, day.Date, today)
	}
	return nil
}
