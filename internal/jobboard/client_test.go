package jobboard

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

type capturedRequest struct {
	method      string
	path        string
	query       map[string]string
	auth        string
	origin      string
	contentType string
	body        []byte
}

func newTestClient(t *testing.T, handler func(*capturedRequest, http.ResponseWriter)) (*Client, *[]capturedRequest) {
	t.Helper()
	var seen []capturedRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		query := map[string]string{}
		for key := range r.URL.Query() {
			query[key] = r.URL.Query().Get(key)
		}
		req := capturedRequest{
			method:      r.Method,
			path:        r.URL.Path,
			query:       query,
			auth:        r.Header.Get("authorization"),
			origin:      r.Header.Get("origin"),
			contentType: r.Header.Get("content-type"),
			body:        body,
		}
		seen = append(seen, req)
		w.Header().Set("content-type", "application/json")
		handler(&req, w)
	}))
	t.Cleanup(server.Close)

	cfg := DefaultConfig()
	cfg.APIBase = server.URL + "/api"
	cfg.UploadBase = server.URL
	client, err := New(cfg, staticToken("token-1"))
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, &seen
}

type staticToken string

func (s staticToken) AccessToken() string { return string(s) }

func TestListJobsBuildsFiltersAndPaging(t *testing.T) {
	client, seen := newTestClient(t, func(_ *capturedRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":[{"id":"job-1","title":"Rigging 3D","budget":"150000","already_offered":false,"tag":{"id":"tag-1","name":"Desain Grafis"}}],"meta":{"page_size":20,"current_page":1,"total_count":1,"total_pages":1}}`))
	})

	list, err := client.ListJobs(context.Background(), ListJobsOptions{TagID: "tag-1"})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != "job-1" {
		t.Fatalf("jobs = %+v", list.Data)
	}
	// budget arrives as a string here and must still decode
	if list.Data[0].Budget.String() != "150000" {
		t.Fatalf("budget = %q", list.Data[0].Budget.String())
	}

	req := (*seen)[0]
	if req.path != "/api/jobs" || req.method != http.MethodGet {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	if req.query["page"] != "1" || req.query["page_size"] != "20" {
		t.Fatalf("paging = %+v", req.query)
	}
	if req.query["order_by[]"] != "inserted_at" || req.query["order_directions[]"] != "desc" {
		t.Fatalf("ordering = %+v", req.query)
	}
	// filters are index-encoded; kind, search, and tag_id are sorted for stability
	found := map[string]string{}
	for key, value := range req.query {
		if strings.HasPrefix(key, "filters[") && strings.HasSuffix(key, "[field]") {
			index := strings.TrimSuffix(strings.TrimPrefix(key, "filters["), "][field]")
			found[value] = req.query["filters["+index+"][value]"]
		}
	}
	if found["kind"] != "standard" || found["tag_id"] != "tag-1" {
		t.Fatalf("filters = %+v", found)
	}
	if _, ok := found["search"]; ok {
		t.Fatal("search must not be sent as an API filter; it is matched locally")
	}
	if req.auth != "Bearer token-1" || req.origin == "" {
		t.Fatalf("auth = %q origin = %q", req.auth, req.origin)
	}
}

func TestJobAndOffersAndTags(t *testing.T) {
	client, seen := newTestClient(t, func(req *capturedRequest, w http.ResponseWriter) {
		switch {
		case strings.HasSuffix(req.path, "/offers"):
			_, _ = w.Write([]byte(`{"data":[{"id":"offer-1","budget":150000}]}`))
		case strings.HasSuffix(req.path, "/tags"):
			_, _ = w.Write([]byte(`{"data":[{"id":"tag-1","name":"Desain Grafis","sort":1}]}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"id":"job-1","description":"full brief"}}`))
		}
	})
	ctx := context.Background()

	job, err := client.Job(ctx, "job-1")
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if !strings.Contains(string(job), "full brief") {
		t.Fatalf("job = %s", job)
	}

	offers, err := client.JobOffers(ctx, "job-1")
	if err != nil {
		t.Fatalf("offers: %v", err)
	}
	if !strings.Contains(string(offers), "offer-1") {
		t.Fatalf("offers = %s", offers)
	}

	tags, err := client.Tags(ctx)
	if err != nil {
		t.Fatalf("tags: %v", err)
	}
	if len(tags) != 1 || tags[0].Name != "Desain Grafis" {
		t.Fatalf("tags = %+v", tags)
	}

	if len(*seen) != 3 {
		t.Fatalf("requests = %d", len(*seen))
	}
	if _, err := client.Job(ctx, ""); err == nil {
		t.Fatal("expected job id error")
	}
}

func TestQuotaAndMyOffers(t *testing.T) {
	client, _ := newTestClient(t, func(req *capturedRequest, w http.ResponseWriter) {
		if strings.HasSuffix(req.path, "/me") {
			_, _ = w.Write([]byte(`{"freelance_offers_quota":{"max_freelance_offers_count":10,"current_freelance_offers_count":2,"reached_quota":false},"jobs_quota":{"current_jobs_count":0,"max_jobs_count":6,"reached_quota":false}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"offer-1"}],"meta":{"page_size":5,"current_page":2,"total_count":6,"total_pages":2}}`))
	})
	ctx := context.Background()

	quota, err := client.Quota(ctx)
	if err != nil {
		t.Fatalf("quota: %v", err)
	}
	if quota.FreelanceOffers.Max != 10 || quota.FreelanceOffers.Current != 2 {
		t.Fatalf("quota = %+v", quota)
	}

	data, meta, err := client.MyOffers(ctx, 2, 5)
	if err != nil {
		t.Fatalf("my offers: %v", err)
	}
	if !strings.Contains(string(data), "offer-1") || meta.TotalCount != 6 {
		t.Fatalf("offers = %s meta = %+v", data, meta)
	}
}

func TestOfferValidation(t *testing.T) {
	valid := Offer{
		Description: strings.Repeat("a", MinDescriptionChars),
		Budget:      150000,
		WorkingDays: 5,
		BriefURL:    "https://example.com/portfolio",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid offer rejected: %v", err)
	}

	short := valid
	short.Description = "too short"
	if err := short.Validate(); err == nil {
		t.Fatal("expected description length error")
	}

	long := valid
	long.Description = strings.Repeat("a", MaxDescriptionChars+1)
	if err := long.Validate(); err == nil {
		t.Fatal("expected description max error")
	}

	noBudget := valid
	noBudget.Budget = 0
	if err := noBudget.Validate(); err == nil {
		t.Fatal("expected budget error")
	}

	noDays := valid
	noDays.WorkingDays = 0
	if err := noDays.Validate(); err == nil {
		t.Fatal("expected working days error")
	}

	noBrief := valid
	noBrief.BriefURL = ""
	if err := noBrief.Validate(); err == nil {
		t.Fatal("expected brief error")
	}
	withFile := noBrief
	withFile.BriefFiles = []BriefFile{{URL: "https://cdn/file"}}
	if err := withFile.Validate(); err != nil {
		t.Fatalf("brief file should satisfy the brief requirement: %v", err)
	}
}

func TestCreateOfferWrapsPayload(t *testing.T) {
	client, seen := newTestClient(t, func(_ *capturedRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"id":"offer-9"}}`))
	})

	offer := Offer{
		ProductID:   "svc-1",
		Description: strings.Repeat("b", 150),
		Budget:      500000,
		WorkingDays: 7,
		BriefURL:    "https://example.com/portfolio",
	}
	data, err := client.CreateOffer(context.Background(), "job-1", offer)
	if err != nil {
		t.Fatalf("create offer: %v", err)
	}
	if !strings.Contains(string(data), "offer-9") {
		t.Fatalf("data = %s", data)
	}

	req := (*seen)[0]
	if req.method != http.MethodPost || req.path != "/api/jobs/job-1/offers" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}
	var body struct {
		Offer Offer `json:"job_freelance_offer"`
	}
	if err := json.Unmarshal(req.body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Offer.ProductID != "svc-1" || body.Offer.Budget != 500000 || body.Offer.WorkingDays != 7 {
		t.Fatalf("payload = %+v", body.Offer)
	}
}

func TestDeleteOfferAndErrorEnvelope(t *testing.T) {
	client, seen := newTestClient(t, func(req *capturedRequest, w http.ResponseWriter) {
		if strings.Contains(req.path, "missing") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errors":{"detail":"Not Found"}}`))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	ctx := context.Background()

	if err := client.DeleteOffer(ctx, "offer-1"); err != nil {
		t.Fatalf("delete offer: %v", err)
	}
	if req := (*seen)[0]; req.method != http.MethodDelete || req.path != "/api/job-freelance-offers/offer-1" {
		t.Fatalf("request = %s %s", req.method, req.path)
	}

	err := client.DeleteOffer(ctx, "missing")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Detail != "Not Found" {
		t.Fatalf("err = %v", err)
	}
	if err := client.DeleteOffer(ctx, ""); err == nil {
		t.Fatal("expected offer id error")
	}
}

func TestUploadBrief(t *testing.T) {
	client, seen := newTestClient(t, func(_ *capturedRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"id":"brief-1","url":"https://cdn/brief.pdf"}}`))
	})

	brief, err := client.UploadBrief(context.Background(), "job-1", "brief.pdf", "application/pdf", []byte("pdf"))
	if err != nil {
		t.Fatalf("upload brief: %v", err)
	}
	if brief.URL != "https://cdn/brief.pdf" || brief.ID != "brief-1" {
		t.Fatalf("brief = %+v", brief)
	}

	req := (*seen)[0]
	if req.path != "/upload/v2/jobboard/brief" {
		t.Fatalf("path = %q", req.path)
	}
	if req.query["file_name"] != "brief.pdf" || req.query["job_id"] != "job-1" {
		t.Fatalf("query = %+v", req.query)
	}
	if req.contentType != "application/pdf" || req.auth != "Bearer token-1" {
		t.Fatalf("headers = %q %q", req.contentType, req.auth)
	}

	ctx := context.Background()
	if _, err := client.UploadBrief(ctx, "", "a.pdf", "", []byte("x")); err == nil {
		t.Fatal("expected job id error")
	}
	if _, err := client.UploadBrief(ctx, "job-1", "a.pdf", "", nil); err == nil {
		t.Fatal("expected empty file error")
	}
	if _, err := client.UploadBrief(ctx, "job-1", "a.pdf", "", make([]byte, MaxBriefBytes+1)); err == nil {
		t.Fatal("expected size error")
	}
}

func TestBidSchemaDocumentsFields(t *testing.T) {
	schema := BidSchema()
	fields, ok := schema["fields"].(map[string]any)
	if !ok {
		t.Fatalf("fields = %T", schema["fields"])
	}
	for _, want := range []string{"product_id", "description", "budget", "working_days", "brief_url", "brief_files"} {
		if _, ok := fields[want]; !ok {
			t.Fatalf("schema missing %s", want)
		}
	}
	if steps, ok := schema["workflow"].([]string); !ok || len(steps) < 4 {
		t.Fatalf("workflow = %v", schema["workflow"])
	}
}

func TestSearchMatchesLocallyAcrossPages(t *testing.T) {
	client, seen := newTestClient(t, func(req *capturedRequest, w http.ResponseWriter) {
		switch req.query["page"] {
		case "1":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"job-1","title":"Butuh desain logo","description":"branding"},
				{"id":"job-2","title":"Website company profile","description":"butuh landing page"}],
				"meta":{"page_size":50,"current_page":1,"total_count":3,"total_pages":2}}`))
		default:
			_, _ = w.Write([]byte(`{"data":[
				{"id":"job-3","title":"Integrasi API","description":"perlu chatbot whatsapp untuk toko"}],
				"meta":{"page_size":50,"current_page":2,"total_count":3,"total_pages":2}}`))
		}
	})

	list, err := client.ListJobs(context.Background(), ListJobsOptions{Search: "chatbot", PageSize: 5})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != "job-3" {
		t.Fatalf("matches = %+v", list.Data)
	}
	if len(*seen) != 2 {
		t.Fatalf("expected two pages scanned, got %d", len(*seen))
	}

	// title matches count too, and the scan stops once PageSize is reached
	list, err = client.ListJobs(context.Background(), ListJobsOptions{Search: "website", PageSize: 1})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(list.Data) != 1 || list.Data[0].ID != "job-2" {
		t.Fatalf("matches = %+v", list.Data)
	}
}
