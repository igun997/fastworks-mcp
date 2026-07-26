package fastwork

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
)

// maxUploadBytes caps a single media upload (10 MiB).
const maxUploadBytes = 10 << 20

// ProductSection selects which part of a service to read.
type ProductSection string

// Sections exposed by the product API.
const (
	SectionBasic    ProductSection = "basic"
	SectionPackages ProductSection = "packages"
	SectionMedia    ProductSection = "media"
	SectionMetadata ProductSection = "metadata"
	SectionDetail   ProductSection = "detail"
)

var productSectionOps = map[ProductSection]string{
	SectionBasic:    "/v1/products.getBasic",
	SectionPackages: "/v1/products.getPackages",
	SectionMedia:    "/v1/products.getMedia",
	SectionMetadata: "/v1/products.getMetadata",
	SectionDetail:   "/v1/products.getDetail",
}

// ParseProductSection validates a section name.
func ParseProductSection(value string) (ProductSection, error) {
	section := ProductSection(strings.ToLower(strings.TrimSpace(value)))
	if section == "" {
		return SectionBasic, nil
	}
	if _, ok := productSectionOps[section]; !ok {
		return "", fmt.Errorf("unknown product section %q: use basic, packages, media, metadata, or detail", value)
	}
	return section, nil
}

// ProductSection reads one section of a service.
func (c *Client) ProductSection(ctx context.Context, productID string, section ProductSection) (json.RawMessage, error) {
	if productID == "" {
		return nil, errors.New("product section: product id is required")
	}
	op, ok := productSectionOps[section]
	if !ok {
		return nil, fmt.Errorf("product section: unknown section %q", section)
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, op, map[string]any{"product_id": productID}, &envelope); err != nil {
		return nil, fmt.Errorf("product %s: %w", section, err)
	}
	return envelope.Data, nil
}

// ListProducts lists the seller's products. withLive includes live snapshots.
func (c *Client) ListProducts(ctx context.Context, withLive bool) (json.RawMessage, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/v1/products.listByUser", map[string]any{"with_live": withLive}, &envelope); err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}
	return envelope.Data, nil
}

// CreateProductDraft creates an empty draft service and returns its payload.
// The draft consumes one product slot until it is removed.
func (c *Client) CreateProductDraft(ctx context.Context) (json.RawMessage, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/v1/products.create", map[string]any{}, &envelope); err != nil {
		return nil, fmt.Errorf("create product: %w", err)
	}
	return envelope.Data, nil
}

// UpdateProduct saves service fields. The payload mirrors the seller form and
// must include product_id.
func (c *Client) UpdateProduct(ctx context.Context, payload map[string]any) (json.RawMessage, error) {
	if payload == nil {
		return nil, errors.New("update product: payload is required")
	}
	if id, _ := payload["product_id"].(string); id == "" {
		return nil, errors.New("update product: payload must include product_id")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/v1/products.update", payload, &envelope); err != nil {
		return nil, fmt.Errorf("update product: %w", err)
	}
	return envelope.Data, nil
}

// SubmitProduct sends a draft for review.
func (c *Client) SubmitProduct(ctx context.Context, productID string) (json.RawMessage, error) {
	if productID == "" {
		return nil, errors.New("submit product: product id is required")
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/v1/products.submit", map[string]any{"product_id": productID}, &envelope); err != nil {
		return nil, fmt.Errorf("submit product: %w", err)
	}
	return envelope.Data, nil
}

// SetProductVisible shows or hides an approved service in search.
func (c *Client) SetProductVisible(ctx context.Context, productID string, show bool) error {
	if productID == "" {
		return errors.New("set product visibility: product id is required")
	}
	_, err := c.API(ctx, http.MethodPut, "/api/v4/products/"+productID+"/show", map[string]any{"show": show}, nil)
	if err != nil {
		return fmt.Errorf("set product visibility: %w", err)
	}
	return nil
}

// RemoveProduct deletes a service. This frees a product slot and cannot be
// undone from the API.
func (c *Client) RemoveProduct(ctx context.Context, productID string) error {
	if productID == "" {
		return errors.New("remove product: product id is required")
	}
	_, err := c.API(ctx, http.MethodPut, "/api/product/"+productID+"/remove", map[string]any{}, nil)
	if err != nil {
		return fmt.Errorf("remove product: %w", err)
	}
	return nil
}

// UpdateAutoMessage sets the automatic first reply for a service.
func (c *Client) UpdateAutoMessage(ctx context.Context, productID, message string, enable bool) error {
	if productID == "" {
		return errors.New("auto message: product id is required")
	}
	_, err := c.API(ctx, http.MethodPost, "/v1/products.updateAutoMessage", map[string]any{
		"product_id":          productID,
		"auto_message":        message,
		"enable_auto_message": enable,
	}, nil)
	if err != nil {
		return fmt.Errorf("auto message: %w", err)
	}
	return nil
}

// Categories lists categories with their subcategories and minimum prices.
func (c *Client) Categories(ctx context.Context) (json.RawMessage, error) {
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if _, err := c.API(ctx, http.MethodPost, "/v1/categories.listWithSubcategories", map[string]any{}, &envelope); err != nil {
		return nil, fmt.Errorf("categories: %w", err)
	}
	return envelope.Data, nil
}

// UploadProductMedia uploads one image or video for a service album. The body
// is sent raw with the given content type, matching the seller web app.
func (c *Client) UploadProductMedia(ctx context.Context, productID, fileName, contentType string, data []byte) (json.RawMessage, error) {
	switch {
	case productID == "":
		return nil, errors.New("upload media: product id is required")
	case fileName == "":
		return nil, errors.New("upload media: file name is required")
	case len(data) == 0:
		return nil, errors.New("upload media: file is empty")
	case len(data) > maxUploadBytes:
		return nil, fmt.Errorf("upload media: file is %d bytes, limit is %d", len(data), maxUploadBytes)
	}
	if contentType == "" {
		contentType = ContentTypeFor(fileName)
	}

	resp, err := c.Do(ctx, Request{
		Method: http.MethodPost,
		URL:    "/upload/v2/product",
		Base:   c.cfg.APIBase,
		Query:  url.Values{"file_name": {fileName}, "product_id": {productID}},
		Body:   data,
		Headers: map[string]string{
			"content-type": contentType,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("upload media: %w", err)
	}
	return resp.Body, nil
}

// ContentTypeFor guesses a media content type from a file name.
func ContentTypeFor(fileName string) string {
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName))); ct != "" {
		return ct
	}
	return "application/octet-stream"
}
