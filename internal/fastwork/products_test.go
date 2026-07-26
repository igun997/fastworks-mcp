package fastwork

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type productBackend struct {
	server      *httptest.Server
	lastUpdate  map[string]any
	uploadQuery map[string]string
	uploadBody  []byte
	uploadType  string
	removed     string
	showPayload map[string]any
}

func newProductBackend(t *testing.T) *productBackend {
	t.Helper()
	backend := &productBackend{}
	mux := http.NewServeMux()

	mux.HandleFunc("/v1/products.create", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"product_id":"draft-1"}}`))
	})
	mux.HandleFunc("/v1/products.getBasic", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["product_id"] != "draft-1" {
			http.Error(w, "bad product", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"id":"draft-1","title":"Draft"}}`))
	})
	mux.HandleFunc("/v1/products.getPackages", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"name":"Basic","price":500000}]}`))
	})
	mux.HandleFunc("/v1/products.update", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&backend.lastUpdate)
		_, _ = w.Write([]byte(`{"data":{"success":true}}`))
	})
	mux.HandleFunc("/v1/products.submit", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"success":true}}`))
	})
	mux.HandleFunc("/v1/products.updateAutoMessage", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"success":true}}`))
	})
	mux.HandleFunc("/v1/categories.listWithSubcategories", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"cat-1","title":"AI","subcategories":[{"id":"sub-1","minimum_price":100000}]}]}`))
	})
	mux.HandleFunc("/v1/products.listByUser", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"draft-1"}]}`))
	})
	mux.HandleFunc("/api/v4/products/draft-1/show", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "want PUT", http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&backend.showPayload)
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	mux.HandleFunc("/api/product/draft-1/remove", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			http.Error(w, "want PUT", http.StatusMethodNotAllowed)
			return
		}
		backend.removed = "draft-1"
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	mux.HandleFunc("/upload/v2/product", func(w http.ResponseWriter, r *http.Request) {
		backend.uploadQuery = map[string]string{
			"file_name":  r.URL.Query().Get("file_name"),
			"product_id": r.URL.Query().Get("product_id"),
		}
		backend.uploadType = r.Header.Get("content-type")
		backend.uploadBody, _ = io.ReadAll(r.Body)
		_, _ = w.Write([]byte(`{"data":{"url":"https://cdn/img.png","thumbnail_url":"https://cdn/thumb.png"}}`))
	})

	backend.server = httptest.NewServer(mux)
	t.Cleanup(backend.server.Close)
	return backend
}

func newProductClient(t *testing.T, backend *productBackend) *Client {
	t.Helper()
	fake := &fakeFastwork{server: backend.server, token: jwtFor(t, "user-1", time.Now().Add(time.Hour))}
	return newTestClient(t, fake)
}

func TestProductLifecycleCalls(t *testing.T) {
	backend := newProductBackend(t)
	client := newProductClient(t, backend)
	ctx := context.Background()

	draft, err := client.CreateProductDraft(ctx)
	if err != nil {
		t.Fatalf("create draft: %v", err)
	}
	if !strings.Contains(string(draft), "draft-1") {
		t.Fatalf("draft = %s", draft)
	}

	basic, err := client.ProductSection(ctx, "draft-1", SectionBasic)
	if err != nil {
		t.Fatalf("get basic: %v", err)
	}
	if !strings.Contains(string(basic), `"title":"Draft"`) {
		t.Fatalf("basic = %s", basic)
	}

	if _, err := client.UpdateProduct(ctx, map[string]any{"product_id": "draft-1", "title": "New"}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if backend.lastUpdate["title"] != "New" || backend.lastUpdate["product_id"] != "draft-1" {
		t.Fatalf("update payload = %+v", backend.lastUpdate)
	}

	if _, err := client.SubmitProduct(ctx, "draft-1"); err != nil {
		t.Fatalf("submit: %v", err)
	}
	if err := client.SetProductVisible(ctx, "draft-1", false); err != nil {
		t.Fatalf("visible: %v", err)
	}
	if backend.showPayload["show"] != false {
		t.Fatalf("show payload = %+v", backend.showPayload)
	}
	if err := client.UpdateAutoMessage(ctx, "draft-1", "hi", true); err != nil {
		t.Fatalf("auto message: %v", err)
	}
	if _, err := client.Categories(ctx); err != nil {
		t.Fatalf("categories: %v", err)
	}
	if _, err := client.ListProducts(ctx, true); err != nil {
		t.Fatalf("list products: %v", err)
	}
	if err := client.RemoveProduct(ctx, "draft-1"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if backend.removed != "draft-1" {
		t.Fatal("remove not called")
	}
}

func TestUploadProductMedia(t *testing.T) {
	backend := newProductBackend(t)
	client := newProductClient(t, backend)

	payload := []byte{0x89, 'P', 'N', 'G'}
	result, err := client.UploadProductMedia(context.Background(), "draft-1", "cover.png", "", payload)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if !strings.Contains(string(result), "thumbnail_url") {
		t.Fatalf("result = %s", result)
	}
	if backend.uploadQuery["file_name"] != "cover.png" || backend.uploadQuery["product_id"] != "draft-1" {
		t.Fatalf("query = %+v", backend.uploadQuery)
	}
	if backend.uploadType != "image/png" {
		t.Fatalf("content type = %q, want image/png", backend.uploadType)
	}
	if string(backend.uploadBody) != string(payload) {
		t.Fatalf("body = %q", backend.uploadBody)
	}
}

func TestUploadValidation(t *testing.T) {
	backend := newProductBackend(t)
	client := newProductClient(t, backend)
	ctx := context.Background()

	if _, err := client.UploadProductMedia(ctx, "", "a.png", "", []byte("x")); err == nil {
		t.Fatal("expected product id error")
	}
	if _, err := client.UploadProductMedia(ctx, "draft-1", "", "", []byte("x")); err == nil {
		t.Fatal("expected file name error")
	}
	if _, err := client.UploadProductMedia(ctx, "draft-1", "a.png", "", nil); err == nil {
		t.Fatal("expected empty file error")
	}
	if _, err := client.UploadProductMedia(ctx, "draft-1", "a.png", "", make([]byte, maxUploadBytes+1)); err == nil {
		t.Fatal("expected size limit error")
	}
}

func TestUpdateProductRequiresID(t *testing.T) {
	backend := newProductBackend(t)
	client := newProductClient(t, backend)
	if _, err := client.UpdateProduct(context.Background(), map[string]any{"title": "x"}); err == nil {
		t.Fatal("expected product_id error")
	}
	if _, err := client.UpdateProduct(context.Background(), nil); err == nil {
		t.Fatal("expected payload error")
	}
}

func TestParseProductSection(t *testing.T) {
	for input, want := range map[string]ProductSection{
		"":         SectionBasic,
		"basic":    SectionBasic,
		"PACKAGES": SectionPackages,
		"media":    SectionMedia,
		"metadata": SectionMetadata,
		"detail":   SectionDetail,
	} {
		got, err := ParseProductSection(input)
		if err != nil {
			t.Fatalf("parse %q: %v", input, err)
		}
		if got != want {
			t.Fatalf("parse %q = %q, want %q", input, got, want)
		}
	}
	if _, err := ParseProductSection("nope"); err == nil {
		t.Fatal("expected error")
	}
}

func TestContentTypeFor(t *testing.T) {
	if got := ContentTypeFor("cover.PNG"); got != "image/png" {
		t.Fatalf("png = %q", got)
	}
	if got := ContentTypeFor("data.json"); !strings.HasPrefix(got, "application/json") {
		t.Fatalf("json = %q", got)
	}
	if got := ContentTypeFor("weird.zzz"); got != "application/octet-stream" {
		t.Fatalf("fallback = %q", got)
	}
}

func TestProductSchemaIsSelfConsistent(t *testing.T) {
	schema := ProductSchema()
	fields, ok := schema["fields"].([]FieldSpec)
	if !ok || len(fields) < 15 {
		t.Fatalf("fields = %T len %d", schema["fields"], len(fields))
	}

	sections := map[string]bool{"all": true, "basic-info": true, "searchable-info": true, "packages": true, "album": true}
	names := map[string]bool{}
	for _, spec := range fields {
		if spec.Name == "" || spec.Type == "" || spec.Notes == "" {
			t.Fatalf("incomplete spec: %+v", spec)
		}
		if !sections[spec.Section] {
			t.Fatalf("unknown section %q for %s", spec.Section, spec.Name)
		}
		if names[spec.Name] {
			t.Fatalf("duplicate field %s", spec.Name)
		}
		names[spec.Name] = true
	}
	for _, want := range []string{
		"product_id", "title", "description", "base_price", "category_id", "subcategory_id",
		"cover_image", "tags", "packages", "package_type", "images", "videos",
	} {
		if !names[want] {
			t.Fatalf("schema missing field %s", want)
		}
	}

	if len(ProductWorkflow()) < 5 {
		t.Fatal("workflow should describe the full create-to-submit path")
	}
	limits := ProductLimits()
	if limits["title_max_chars"] != MaxTitleChars || limits["description_min_chars"] != MinDescriptionChar {
		t.Fatalf("limits mismatch: %+v", limits)
	}
	if _, ok := schema["read_sections"].(map[string]string); !ok {
		t.Fatalf("read_sections = %T", schema["read_sections"])
	}
}

func TestProductBasicRoundTrip(t *testing.T) {
	raw := `{"title":"Chatbot","description":"desc","base_price":500000,"category_id":"cat","subcategory_id":"sub","cover_image":{"url":"u","thumbnail_url":"t","caption":null},"support_online":true,"region_ids":[]}`
	var basic ProductBasic
	if err := json.Unmarshal([]byte(raw), &basic); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if basic.Title == nil || *basic.Title != "Chatbot" {
		t.Fatalf("title = %v", basic.Title)
	}
	if basic.BasePrice == nil || *basic.BasePrice != 500000 {
		t.Fatalf("base price = %v", basic.BasePrice)
	}
	if basic.CoverImage == nil || basic.CoverImage.URL != "u" {
		t.Fatalf("cover = %+v", basic.CoverImage)
	}
	if basic.SupportOnline == nil || !*basic.SupportOnline {
		t.Fatalf("support online = %v", basic.SupportOnline)
	}
}
