package fastwork

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Presence marks the seller as online for today. The seller web app sends this
// on every page load; the weekly check-in grid is driven by it.
func (c *Client) Presence(ctx context.Context, userID string) error {
	if userID == "" {
		userID = c.Session().UserID
	}
	if userID == "" {
		return ErrNoSession
	}
	_, err := c.API(ctx, http.MethodPut, "/api/v4/user/"+userID+"/online-stats", nil, nil)
	if err != nil {
		return fmt.Errorf("presence: %w", err)
	}
	return nil
}

// OnlineDay is one cell of the weekly check-in grid.
type OnlineDay struct {
	Date      string `json:"date"`
	CheckedIn *bool  `json:"checked_in"`
	IsToday   bool   `json:"is_today"`
}

// BehaviorStats is the seller scorecard shown on the stats page.
type BehaviorStats struct {
	DisplayName       string      `json:"display_name"`
	Image             string      `json:"image"`
	Rating            float64     `json:"rating"`
	ResponseTime      float64     `json:"response_time"`
	WeeklyOnlineStats []OnlineDay `json:"weekly_online_stats"`
	Raw               json.RawMessage
}

// BehaviorStats fetches seller rating, response time, and check-in streak.
func (c *Client) BehaviorStats(ctx context.Context) (*BehaviorStats, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/user/v2/seller.getBehaviorStats", map[string]any{}, &envelope); err != nil {
		return nil, fmt.Errorf("behavior stats: %w", err)
	}
	stats := &BehaviorStats{Raw: envelope.Data}
	if err := json.Unmarshal(envelope.Data, stats); err != nil {
		return nil, fmt.Errorf("behavior stats: decode: %w", err)
	}
	return stats, nil
}

// ProductStats returns per-product performance counters.
func (c *Client) ProductStats(ctx context.Context, productID string) (json.RawMessage, error) {
	if productID == "" {
		return nil, fmt.Errorf("product stats: product id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/api/v4/product.getStats", map[string]any{"product_id": productID}, &envelope); err != nil {
		return nil, fmt.Errorf("product stats: %w", err)
	}
	return envelope.Data, nil
}

// ProductMonthlyStats returns the monthly series for one product.
func (c *Client) ProductMonthlyStats(ctx context.Context, productID string) (json.RawMessage, error) {
	if productID == "" {
		return nil, fmt.Errorf("product monthly stats: product id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/api/v4/product.getMonthlyStats", map[string]any{"product_id": productID}, &envelope); err != nil {
		return nil, fmt.Errorf("product monthly stats: %w", err)
	}
	return envelope.Data, nil
}

// MonthlyIncomePoint is one month of seller income.
type MonthlyIncomePoint struct {
	CompletedOrders  json.Number `json:"completed_orders"`
	Date             string      `json:"date"`
	SellerEarnAmount json.Number `json:"seller_earn_amounts"`
}

const sellerMonthlyIncomeQuery = `query { sellerMonthlyIncome { data { completed_orders, date, seller_earn_amounts } } }`

// MonthlyIncome returns the seller income series used by the dashboard chart.
func (c *Client) MonthlyIncome(ctx context.Context) ([]MonthlyIncomePoint, error) {
	var out struct {
		SellerMonthlyIncome struct {
			Data []MonthlyIncomePoint `json:"data"`
		} `json:"sellerMonthlyIncome"`
	}
	if _, err := c.GraphQL(ctx, sellerMonthlyIncomeQuery, nil, &out); err != nil {
		return nil, err
	}
	return out.SellerMonthlyIncome.Data, nil
}

const sellerProductMonthlyStatsQuery = `query { sellerProductMonthlyStats { total { views, inquiries, payments, completed_orders, seller_earn_amounts } data { date, views, inquiries, payments, completed_orders, seller_earn_amounts, product { id, title } } } }`

// ProductMonthlyOverview returns aggregated product performance per month.
func (c *Client) ProductMonthlyOverview(ctx context.Context) (json.RawMessage, error) {
	data, err := c.GraphQL(ctx, sellerProductMonthlyStatsQuery, nil, nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		SellerProductMonthlyStats json.RawMessage `json:"sellerProductMonthlyStats"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("product monthly overview: decode: %w", err)
	}
	return out.SellerProductMonthlyStats, nil
}

// Withdrawal is one withdrawal record.
type Withdrawal struct {
	ID              string `json:"id"`
	UserID          string `json:"user_id"`
	WithdrawalCode  string `json:"withdrawal_code"`
	ReceivedAmount  string `json:"received_amount"`
	RequestedAmount string `json:"requested_amount"`
	Approved        bool   `json:"approved"`
	ApprovedAt      string `json:"approved_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	BankName        string `json:"bank_name"`
	BankFullName    string `json:"bank_full_name"`
	BankAccount     string `json:"bank_account"`
	BankBranch      string `json:"bank_branch"`
}

const withdrawalsQuery = `query ($month: Int, $year: Int) { withdrawals (month: $month, year: $year) { id, user_id, received_amount, approved, approved_at, created_at, updated_at, withdrawal_code, requested_amount, bank_branch, bank_full_name, bank_name, bank_account } }`

// Withdrawals lists withdrawals for a month. Zero month/year means current.
func (c *Client) Withdrawals(ctx context.Context, month, year int) ([]Withdrawal, error) {
	now := time.Now()
	if month <= 0 {
		month = int(now.Month())
	}
	if year <= 0 {
		year = now.Year()
	}
	var out struct {
		Withdrawals []Withdrawal `json:"withdrawals"`
	}
	if _, err := c.GraphQL(ctx, withdrawalsQuery, map[string]any{"month": month, "year": year}, &out); err != nil {
		return nil, err
	}
	return out.Withdrawals, nil
}

// WithdrawalDetails returns line items for one withdrawal id.
func (c *Client) WithdrawalDetails(ctx context.Context, id string) (json.RawMessage, error) {
	if id == "" {
		return nil, fmt.Errorf("withdrawal details: id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/api/v4/withdrawal.getDetails", map[string]any{"id": id}, &envelope); err != nil {
		return nil, fmt.Errorf("withdrawal details: %w", err)
	}
	return envelope.Data, nil
}

// BankAccount is a payout destination.
type BankAccount struct {
	BankName     string `json:"bank_name"`
	BankFullName string `json:"bank_full_name"`
	Status       string `json:"status"`
}

// Wallet is the seller balance summary.
type Wallet struct {
	Credits                  string        `json:"credits"`
	PendingWithdrawalCredits string        `json:"pending_withdrawal_credits"`
	BankAccounts             []BankAccount `json:"bank_accounts"`
}

const walletQuery = `query { user { credits, pending_withdrawal_credits, bank_accounts { bank_name, bank_full_name, status } } }`

// Wallet returns available and pending balance plus payout accounts.
func (c *Client) Wallet(ctx context.Context) (*Wallet, error) {
	var out struct {
		User Wallet `json:"user"`
	}
	if _, err := c.GraphQL(ctx, walletQuery, nil, &out); err != nil {
		return nil, err
	}
	return &out.User, nil
}
