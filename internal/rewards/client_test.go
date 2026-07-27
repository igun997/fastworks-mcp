package rewards

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type call struct {
	op     string
	cookie string
	origin string
	body   []byte
}

func newTestClient(t *testing.T, handler func(*call, http.ResponseWriter)) (*Client, *[]call) {
	t.Helper()
	var seen []call
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		c := call{
			op:     strings.TrimPrefix(r.URL.Path, "/api/"),
			cookie: r.Header.Get("cookie"),
			origin: r.Header.Get("origin"),
			body:   body,
		}
		seen = append(seen, c)
		w.Header().Set("content-type", "application/json")
		handler(&c, w)
	}))
	t.Cleanup(server.Close)

	cfg := DefaultConfig()
	cfg.APIBase = server.URL + "/api"
	client, err := New(cfg, staticToken("token-1"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, &seen
}

type staticToken string

func (s staticToken) AccessToken() string { return string(s) }

func TestPointsUsesCookieAuth(t *testing.T) {
	client, seen := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"points":11,"points_value":4400,"expiring_points":0,"expiring_points_date":"2026-07-31T00:00:00Z","user_id":"user-1"}}`))
	})

	points, err := client.Points(context.Background())
	if err != nil {
		t.Fatalf("points: %v", err)
	}
	if points.Points != 11 || points.PointsValue != 4400 {
		t.Fatalf("points = %+v", points)
	}
	req := (*seen)[0]
	if req.op != "points.getByUser" {
		t.Fatalf("op = %q", req.op)
	}
	if !strings.Contains(req.cookie, "accessToken=token-1") {
		t.Fatalf("cookie = %q", req.cookie)
	}
	if req.origin == "" {
		t.Fatal("origin header must be set")
	}
}

func TestMissionsClaimState(t *testing.T) {
	client, _ := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":true,"result":[
			{"id":"m1","name":"Daily","type":"daily_checkin","points":1,"active":true,"user_challenge_completed":true},
			{"id":"m2","name":"First hire","type":"has_approved_order","points":5,"active":true,"user_challenge_completed":false},
			{"id":"m3","name":"Old","type":"legacy","points":5,"active":false,"user_challenge_completed":false}]}`))
	})

	missions, err := client.Missions(context.Background())
	if err != nil {
		t.Fatalf("missions: %v", err)
	}
	if len(missions) != 3 {
		t.Fatalf("missions = %d", len(missions))
	}
	if !missions[0].Claimed() || missions[1].Claimed() {
		t.Fatalf("claim state = %v, %v", missions[0].Claimed(), missions[1].Claimed())
	}
}

func TestClaimMissionSendsMissionID(t *testing.T) {
	client, seen := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"points":5}}`))
	})

	result, err := client.ClaimMission(context.Background(), "m2")
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if !strings.Contains(string(result), "5") {
		t.Fatalf("result = %s", result)
	}
	var body map[string]any
	if err := json.Unmarshal((*seen)[0].body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["mission_id"] != "m2" {
		t.Fatalf("body = %+v", body)
	}
	if _, err := client.ClaimMission(context.Background(), ""); err == nil {
		t.Fatal("expected mission id error")
	}
}

func TestBusinessErrorsArriveAsOKFalse(t *testing.T) {
	client, _ := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		// the backend answers HTTP 200 with ok=false for business errors
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"MISSIONS_ALREADY_COMPLETED_BY_USER","detail":"Anda telah menyelesaikan misi ini"}}`))
	})

	_, err := client.ClaimMission(context.Background(), "m1")
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if !apiErr.AlreadyCompleted() {
		t.Fatalf("code = %q", apiErr.Code)
	}
	if !strings.Contains(apiErr.Error(), "menyelesaikan") {
		t.Fatalf("error text = %q", apiErr.Error())
	}
}

func TestValidationErrorDetailIsPreserved(t *testing.T) {
	client, _ := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"SCHEMA_VALIDATION_FAILED","detail":{"mission_id":["can't be blank"]},"validation":true}}`))
	})
	err := client.Call(context.Background(), "missions.challenge", map[string]any{}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(apiErr.Detail, "mission_id") {
		t.Fatalf("detail = %q", apiErr.Detail)
	}
}

func TestClaimAllReportsPerMissionOutcome(t *testing.T) {
	client, _ := newTestClient(t, func(c *call, w http.ResponseWriter) {
		if c.op == "missions.list" {
			_, _ = w.Write([]byte(`{"ok":true,"result":[
				{"id":"m1","name":"Daily","points":1,"active":true,"user_challenge_completed":true},
				{"id":"m2","name":"First hire","points":5,"active":true,"user_challenge_completed":false},
				{"id":"m3","name":"Repeat hire","points":5,"active":true,"user_challenge_completed":false},
				{"id":"m4","name":"Inactive","points":5,"active":false,"user_challenge_completed":false}]}`))
			return
		}
		var body map[string]any
		_ = json.Unmarshal(c.body, &body)
		if body["mission_id"] == "m3" {
			_, _ = w.Write([]byte(`{"ok":false,"error":{"code":"MISSIONS_CONDITION_NOT_MET","detail":"belum tercapai"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"points":5}}`))
	})

	results, err := client.ClaimAll(context.Background())
	if err != nil {
		t.Fatalf("claim all: %v", err)
	}
	if len(results) != 3 {
		t.Fatalf("results = %+v", results)
	}
	byID := map[string]ClaimResult{}
	for _, result := range results {
		byID[result.MissionID] = result
	}
	if byID["m1"].Claimed || byID["m1"].Reason != "already claimed" {
		t.Fatalf("m1 = %+v", byID["m1"])
	}
	if !byID["m2"].Claimed || byID["m2"].Points != 5 {
		t.Fatalf("m2 = %+v", byID["m2"])
	}
	if byID["m3"].Claimed || !strings.Contains(byID["m3"].Reason, "CONDITION_NOT_MET") {
		t.Fatalf("m3 = %+v", byID["m3"])
	}
	if _, ok := byID["m4"]; ok {
		t.Fatal("inactive missions should be skipped entirely")
	}
}

func TestHistoryPaging(t *testing.T) {
	client, seen := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":true,"result":[{"name":"Misi: Daily","points":1,"transaction_type":"earn","inserted_at":"2026-07-26T23:13:30Z"}]}`))
	})

	entries, err := client.EarnHistory(context.Background(), 2, 5)
	if err != nil {
		t.Fatalf("earn history: %v", err)
	}
	if len(entries) != 1 || entries[0].Points != 1 {
		t.Fatalf("entries = %+v", entries)
	}
	var body map[string]any
	if err := json.Unmarshal((*seen)[0].body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["page"].(float64) != 2 || body["page_size"].(float64) != 5 {
		t.Fatalf("paging = %+v", body)
	}
	if (*seen)[0].op != "points.listEarnHistory" {
		t.Fatalf("op = %q", (*seen)[0].op)
	}

	if _, err := client.BurnHistory(context.Background(), 0, 0); err != nil {
		t.Fatalf("burn history: %v", err)
	}
	if (*seen)[1].op != "points.listBurnHistory" {
		t.Fatalf("op = %q", (*seen)[1].op)
	}
}

func TestRewardsAndRedeem(t *testing.T) {
	client, seen := newTestClient(t, func(c *call, w http.ResponseWriter) {
		if c.op == "rewards.list" {
			_, _ = w.Write([]byte(`{"ok":true,"result":[{"id":"r1","name":"Kupon Rp5.000","type":"coupon","points":5,"active":true}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"coupon_code":"ABC123"}}`))
	})
	ctx := context.Background()

	catalog, err := client.Rewards(ctx)
	if err != nil {
		t.Fatalf("rewards: %v", err)
	}
	if len(catalog) != 1 || catalog[0].Points != 5 {
		t.Fatalf("catalog = %+v", catalog)
	}

	result, err := client.Redeem(ctx, "r1")
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if !strings.Contains(string(result), "ABC123") {
		t.Fatalf("result = %s", result)
	}
	var body map[string]any
	if err := json.Unmarshal((*seen)[1].body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["reward_id"] != "r1" {
		t.Fatalf("body = %+v", body)
	}
	if _, err := client.Redeem(ctx, ""); err == nil {
		t.Fatal("expected reward id error")
	}
}

func TestEnrollAndPing(t *testing.T) {
	client, seen := newTestClient(t, func(_ *call, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"points":0,"user_id":"user-1"}}`))
	})
	ctx := context.Background()

	if _, err := client.Enroll(ctx); err != nil {
		t.Fatalf("enroll: %v", err)
	}
	if err := client.Ping(ctx, "user-1"); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if (*seen)[0].op != "points.enroll" || (*seen)[1].op != "user.online" {
		t.Fatalf("ops = %q %q", (*seen)[0].op, (*seen)[1].op)
	}
	if err := client.Ping(ctx, ""); err == nil {
		t.Fatal("expected user id error")
	}
}
