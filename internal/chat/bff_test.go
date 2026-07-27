package chat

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

type bffRequest struct {
	path        string
	query       map[string]string
	contentType string
	origin      string
	cookie      string
	body        []byte
}

func newTestBFF(t *testing.T, handler func(*bffRequest, http.ResponseWriter)) (*BFF, *[]bffRequest) {
	t.Helper()
	var seen []bffRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		query := map[string]string{}
		for key := range r.URL.Query() {
			query[key] = r.URL.Query().Get(key)
		}
		req := bffRequest{
			path:        strings.TrimPrefix(r.URL.Path, "/api/"),
			query:       query,
			contentType: r.Header.Get("content-type"),
			origin:      r.Header.Get("origin"),
			cookie:      r.Header.Get("cookie"),
			body:        body,
		}
		seen = append(seen, req)
		w.Header().Set("content-type", "application/json")
		handler(&req, w)
	}))
	t.Cleanup(server.Close)

	t.Setenv("FASTWORK_CHAT_BFF_BASE", server.URL+"/api")
	bff, err := NewBFF(DefaultConfig(), StaticToken{Token: "token-1", User: "user-1"})
	if err != nil {
		t.Fatalf("new bff: %v", err)
	}
	return bff, &seen
}

func TestBFFUploadImage(t *testing.T) {
	bff, seen := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"image_url":"https://signed/img","image_object_key":"chats/r1/images/a.png","thumbnail_url":"https://signed/thumb","thumbnail_object_key":"chats/r1/images/b.png"}}`))
	})

	upload, err := bff.UploadImage(context.Background(), "room-1", "cover.png", "", []byte{0x89, 'P', 'N', 'G'})
	if err != nil {
		t.Fatalf("upload image: %v", err)
	}
	if upload.ImageObjectKey != "chats/r1/images/a.png" || upload.ThumbnailObjectKey != "chats/r1/images/b.png" {
		t.Fatalf("upload = %+v", upload)
	}

	req := (*seen)[0]
	if req.path != "upload/upload.chatImage" {
		t.Fatalf("path = %q", req.path)
	}
	if req.query["room_id"] != "room-1" || req.query["file_name"] != "cover.png" {
		t.Fatalf("query = %+v", req.query)
	}
	if req.contentType != "image/png" {
		t.Fatalf("content type = %q", req.contentType)
	}
	if !strings.Contains(req.cookie, "accessToken=token-1") {
		t.Fatalf("cookie = %q", req.cookie)
	}
	// SvelteKit rejects form-like POSTs without a same-origin Origin header.
	if req.origin == "" {
		t.Fatal("origin header must be set")
	}
	if string(req.body) != string([]byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("body = %q", req.body)
	}
}

func TestBFFUploadFile(t *testing.T) {
	bff, seen := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"id":"f1","file_url":"https://signed/file","file_object_key":"chats/r1/files/a.pdf"}}`))
	})

	upload, err := bff.UploadFile(context.Background(), "room-1", "report.pdf", "", []byte("pdf"))
	if err != nil {
		t.Fatalf("upload file: %v", err)
	}
	if upload.FileObjectKey != "chats/r1/files/a.pdf" || upload.ID != "f1" {
		t.Fatalf("upload = %+v", upload)
	}
	if got := (*seen)[0].contentType; got != "application/pdf" {
		t.Fatalf("content type = %q", got)
	}
}

func TestBFFUploadValidation(t *testing.T) {
	bff, _ := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		t.Error("no request expected")
	})
	ctx := context.Background()
	if _, err := bff.UploadImage(ctx, "", "a.png", "", []byte("x")); err == nil {
		t.Fatal("expected room id error")
	}
	if _, err := bff.UploadFile(ctx, "room-1", "", "", []byte("x")); err == nil {
		t.Fatal("expected file name error")
	}
	if _, err := bff.UploadFile(ctx, "room-1", "a.bin", "", nil); err == nil {
		t.Fatal("expected empty file error")
	}
	if _, err := bff.UploadFile(ctx, "room-1", "a.bin", "", make([]byte, maxChatUploadBytes+1)); err == nil {
		t.Fatal("expected size limit error")
	}
}

func TestBFFSubmitWork(t *testing.T) {
	bff, seen := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"ok":true},"ok":true}`))
	})

	files := []WorkFile{
		{URL: "https://drive.example/progress"},
		{URL: "chats/r1/files/a.pdf", FileName: "a.pdf", FileType: "application/pdf", Size: 42},
	}
	if _, err := bff.SubmitWork(context.Background(), "SOD105EI", files); err != nil {
		t.Fatalf("submit work: %v", err)
	}

	req := (*seen)[0]
	if req.path != "v1/orders.submitWork" {
		t.Fatalf("path = %q", req.path)
	}
	var body struct {
		OrderCode string     `json:"order_code"`
		Files     []WorkFile `json:"files"`
	}
	if err := json.Unmarshal(req.body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.OrderCode != "SOD105EI" || len(body.Files) != 2 {
		t.Fatalf("body = %+v", body)
	}
	if body.Files[0].FileName != "" || body.Files[1].Size != 42 {
		t.Fatalf("files = %+v", body.Files)
	}
	if _, err := bff.SubmitWork(context.Background(), "", files); err == nil {
		t.Fatal("expected order code error")
	}
}

func TestBFFCreateQuotationDefaultsAndPayload(t *testing.T) {
	bff, seen := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"id":"quote-1"},"ok":true}`))
	})

	name := "Tahap 1"
	payload := QuotationPayload{
		Quotations: []Quotation{{
			Name:         &name,
			Description:  "Chatbot AI 1 kanal",
			Deliverables: "APK dan dokumentasi",
			DeliveryTime: 7,
			StartingDate: "2026-08-01",
			EndDate:      "2026-08-07",
			Price:        500000,
		}},
	}
	if _, err := bff.CreateQuotation(context.Background(), "order-1", payload); err != nil {
		t.Fatalf("create quotation: %v", err)
	}

	req := (*seen)[0]
	if req.path != "order/order.createQuotation" {
		t.Fatalf("path = %q", req.path)
	}
	var body struct {
		OrderID string           `json:"order_id"`
		Payload QuotationPayload `json:"payload"`
	}
	if err := json.Unmarshal(req.body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.OrderID != "order-1" {
		t.Fatalf("order id = %q", body.OrderID)
	}
	if body.Payload.HiringType != "individual" || body.Payload.Type != "SINGLE" {
		t.Fatalf("defaults not applied: %+v", body.Payload)
	}
	if body.Payload.Quotations[0].Price != 500000 || body.Payload.Quotations[0].DeliveryTime != 7 {
		t.Fatalf("quotation line = %+v", body.Payload.Quotations[0])
	}

	if _, err := bff.CreateQuotation(context.Background(), "order-1", QuotationPayload{}); err == nil {
		t.Fatal("expected error without quotation lines")
	}
	if _, err := bff.CreateQuotation(context.Background(), "", payload); err == nil {
		t.Fatal("expected order id error")
	}
}

func TestBFFReviewBuyer(t *testing.T) {
	bff, seen := newTestBFF(t, func(_ *bffRequest, w http.ResponseWriter) {
		_, _ = w.Write([]byte(`{"data":{"ok":true},"ok":true}`))
	})

	comment := "Brief jelas, komunikasi cepat"
	if _, err := bff.ReviewBuyer(context.Background(), "order-1", BuyerReview{Rating: 5, Description: &comment, NPSScore: 9}); err != nil {
		t.Fatalf("review buyer: %v", err)
	}
	var body struct {
		OrderID string `json:"order_id"`
		Payload struct {
			Rating      int    `json:"rating"`
			Description string `json:"description"`
			NPS         struct {
				Score int `json:"score"`
			} `json:"nps_score"`
		} `json:"payload"`
	}
	if err := json.Unmarshal((*seen)[0].body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Payload.Rating != 5 || body.Payload.NPS.Score != 9 || body.Payload.Description != comment {
		t.Fatalf("payload = %+v", body.Payload)
	}

	if _, err := bff.ReviewBuyer(context.Background(), "order-1", BuyerReview{Rating: 6}); err == nil {
		t.Fatal("expected rating range error")
	}
}

func TestBFFOrderRefAndErrors(t *testing.T) {
	bff, seen := newTestBFF(t, func(req *bffRequest, w http.ResponseWriter) {
		if strings.Contains(string(req.body), "missing") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"errors":{"code":"ORDER_NOT_FOUND","detail":"not found"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":{"order_code":"SOD105EI"},"ok":true}`))
	})

	data, err := bff.Order(context.Background(), OrderRef{OrderCode: "SOD105EI"})
	if err != nil {
		t.Fatalf("order: %v", err)
	}
	if !strings.Contains(string(data), "SOD105EI") {
		t.Fatalf("data = %s", data)
	}
	if (*seen)[0].path != "v1/orders.getForChat" {
		t.Fatalf("path = %q", (*seen)[0].path)
	}

	if _, err := bff.Order(context.Background(), OrderRef{}); err == nil {
		t.Fatal("expected error without identifier")
	}

	_, err = bff.Order(context.Background(), OrderRef{OrderID: "missing"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "ORDER_NOT_FOUND" {
		t.Fatalf("err = %v", err)
	}
}

func TestQuotationSchemaDocumentsFlow(t *testing.T) {
	schema := QuotationSchema()
	line, ok := schema["quotation_line"].(map[string]any)
	if !ok {
		t.Fatalf("quotation_line = %T", schema["quotation_line"])
	}
	for _, field := range []string{"description", "deliverables", "delivery_time", "starting_date", "end_date", "price"} {
		if _, ok := line[field]; !ok {
			t.Fatalf("schema missing %s", field)
		}
	}
	if _, ok := schema["after_acceptance"].([]string); !ok {
		t.Fatalf("after_acceptance = %T", schema["after_acceptance"])
	}
}

func TestNewGalleryIDAndSizeString(t *testing.T) {
	id, err := NewGalleryID()
	if err != nil {
		t.Fatalf("gallery id: %v", err)
	}
	if len(id) != 36 || id[14] != '4' {
		t.Fatalf("gallery id = %q", id)
	}
	if got := SizeString(2048); got != "2.0 KiB" {
		t.Fatalf("size = %q", got)
	}
	if got := SizeString(12); got != "12 B" {
		t.Fatalf("size = %q", got)
	}
}
