package fastwork

import "encoding/json"

// Field limits taken from the seller product form (constants Wg=100, am=5000,
// q3=50 in the seller bundle) and the album uploader.
const (
	MaxTitleChars      = 100
	MinDescriptionChar = 50
	MaxDescriptionChar = 5000
	MaxCaptionChars    = 100
	MaxTags            = 30
	MaxTagChars        = 50
	MaxAlbumImages     = 30
	MaxImageBytes      = 10 << 20
	MaxImagePixels     = 6000
	MaxAutoMessageChar = 4000
	MaxSocialChars     = 100
)

// Package types accepted by products.update.
const (
	PackageTypeList  = "list"
	PackageTypeTable = "table"
)

// Media is an album image or cover image entry.
type Media struct {
	URL          string  `json:"url"`
	ThumbnailURL string  `json:"thumbnail_url,omitempty"`
	Caption      *string `json:"caption"`
}

// Video is an album video entry. Fastwork accepts YouTube URLs.
type Video struct {
	URL string `json:"url"`
}

// Social is an external profile link, accepted only for subcategories whose
// metadata marks socials as supported.
type Social struct {
	Platform string `json:"platform"`
	Name     string `json:"name"`
	URL      string `json:"url"`
}

// Package is one purchasable tier of a service.
type Package struct {
	ID                       string   `json:"id,omitempty"`
	Name                     string   `json:"name"`
	Description              string   `json:"description"`
	Price                    float64  `json:"price"`
	Deliverables             []string `json:"deliverables"`
	DeliveryTimes            int      `json:"delivery_times"`
	RevisionTimes            *int     `json:"revision_times"`
	IsRevisionTimesUnlimited bool     `json:"is_revision_times_unlimited"`
	Active                   bool     `json:"active"`
}

// ProductBasic mirrors the products.getBasic payload and the basic-info part of
// products.update.
type ProductBasic struct {
	ID                     string          `json:"id,omitempty"`
	Title                  *string         `json:"title"`
	Description            *string         `json:"description"`
	BasePrice              *float64        `json:"base_price"`
	CategoryID             *string         `json:"category_id"`
	SubcategoryID          *string         `json:"subcategory_id"`
	CoverImage             *Media          `json:"cover_image,omitempty"`
	Socials                []Social        `json:"socials,omitempty"`
	PackageType            string          `json:"package_type,omitempty"`
	PackageDeliverableList []string        `json:"package_deliverable_list,omitempty"`
	SupportOnline          *bool           `json:"support_online,omitempty"`
	SupportAtPin           *bool           `json:"support_at_pin,omitempty"`
	SupportAtStore         *bool           `json:"support_at_store,omitempty"`
	RegionIDs              []string        `json:"region_ids,omitempty"`
	StoreLocation          json.RawMessage `json:"store_location,omitempty"`
	Metadata               json.RawMessage `json:"metadata,omitempty"`
	LastApprovedAt         *string         `json:"last_approved_at,omitempty"`
}

// FieldSpec documents one writable field of a service.
type FieldSpec struct {
	Name     string `json:"name"`
	Section  string `json:"section"`
	Type     string `json:"type"`
	Required bool   `json:"required_for_submit"`
	Notes    string `json:"notes"`
}

// ProductFieldSpecs is the authoritative list of fields accepted by
// POST /v1/products.update, grouped the way the seller form groups them.
// Send only the fields being changed, always with product_id.
func ProductFieldSpecs() []FieldSpec {
	return []FieldSpec{
		{"product_id", "all", "string (uuid)", true, "Target service. Always required; create one with products.create."},
		{"title", "basic-info", "string", true, "Max 100 characters. Must not contain contact info (phone, email, social handles)."},
		{"description", "basic-info", "string", true, "Min 50, max 5000 characters. Must not contain contact info."},
		{"base_price", "basic-info", "number", true, "Starting price in IDR. Must be >= the subcategory minimum_price from categories.listWithSubcategories."},
		{"category_id", "basic-info", "string (uuid)", true, "Parent category id. Must match the chosen subcategory."},
		{"subcategory_id", "basic-info", "string (uuid)", true, "Subcategory id; drives minimum price and review rules."},
		{"cover_image", "basic-info", "object {url, thumbnail_url, caption}", true, "Use the response of upload/v2/product. Send {} to clear."},
		{"socials", "basic-info", "array of {platform, name, url}", false, "Only accepted when the subcategory metadata allows socials. url must be http(s), each value max 100 chars."},
		{"support_online", "basic-info", "boolean", false, "Service delivered online. Default true on new drafts."},
		{"support_at_pin", "basic-info", "boolean", false, "Service delivered at buyer location; requires region_ids."},
		{"support_at_store", "basic-info", "boolean", false, "Service delivered at seller location; requires store_location."},
		{"region_ids", "basic-info", "array of string (uuid)", false, "Coverage regions for support_at_pin."},
		{"store_location", "basic-info", "object {place_id, note, ...}", false, "Store address for support_at_store; sourced from the maps endpoints."},
		{"tags", "searchable-info", "array of string", false, "Max 30 tags, each max 50 characters, no contact info."},
		{"package_type", "packages", `"list" or "table"`, false, `"table" enables the comparison grid and package_deliverable_list.`},
		{"packages", "packages", "array of package objects", true, "Each: {id, name, description, price, deliverables[], delivery_times, revision_times, is_revision_times_unlimited, active}. delivery_times is in days; leave id empty for new packages."},
		{"package_deliverable_list", "packages", "array of string", false, `Row labels for the comparison grid; only used when package_type is "table".`},
		{"images", "album", "array of {url, thumbnail_url, caption}", true, "Max 30 images. Upload each file first; caption max 100 characters."},
		{"videos", "album", "array of {url}", false, "YouTube URL only; the form accepts a single video."},
	}
}

// ProductWorkflow describes the order of operations for a new service.
func ProductWorkflow() []string {
	return []string{
		"POST /v1/products.create with {} to get a product_id (draft, consumes one product slot).",
		"POST /v1/categories.listWithSubcategories to pick category_id, subcategory_id, and read minimum_price.",
		"POST /upload/v2/product?file_name=…&product_id=… with the raw file bytes for each image; keep url and thumbnail_url.",
		"POST /v1/products.update with product_id plus title, description, base_price, category_id, subcategory_id, cover_image.",
		"POST /v1/products.update with product_id plus images (and videos) for the album.",
		"POST /v1/products.update with product_id plus package_type, packages, package_deliverable_list.",
		"POST /v1/products.update with product_id plus tags for search.",
		"POST /v1/products.submit with {product_id} to send it for review; status becomes pending until Fastwork approves.",
		"After approval, PUT /api/v4/products/{id}/show with {show} controls search visibility.",
	}
}

// ProductLimits reports the numeric limits enforced by the seller form.
func ProductLimits() map[string]any {
	return map[string]any{
		"title_max_chars":         MaxTitleChars,
		"description_min_chars":   MinDescriptionChar,
		"description_max_chars":   MaxDescriptionChar,
		"caption_max_chars":       MaxCaptionChars,
		"tags_max_items":          MaxTags,
		"tag_max_chars":           MaxTagChars,
		"album_max_images":        MaxAlbumImages,
		"image_max_bytes":         MaxImageBytes,
		"image_max_pixels":        MaxImagePixels,
		"auto_message_max_chars":  MaxAutoMessageChar,
		"social_value_max_chars":  MaxSocialChars,
		"base_price_minimum_note": "subcategory minimum_price from categories.listWithSubcategories",
	}
}

// ProductSchema bundles fields, limits, workflow, and section reads for agents.
func ProductSchema() map[string]any {
	return map[string]any{
		"update_endpoint": "POST /v1/products.update (partial patch, product_id required)",
		"read_sections": map[string]string{
			"basic":    "/v1/products.getBasic",
			"packages": "/v1/products.getPackages",
			"media":    "/v1/products.getMedia",
			"metadata": "/v1/products.getMetadata",
			"detail":   "/v1/products.getDetail",
		},
		"fields":   ProductFieldSpecs(),
		"limits":   ProductLimits(),
		"workflow": ProductWorkflow(),
		"validation_notes": []string{
			"Contact information in title, description, tags, captions, or social fields is rejected by Fastwork.",
			"base_price below the subcategory minimum_price is rejected.",
			"Drafts can be saved with partial data; submit enforces title, description, cover image, price, and at least one package.",
			"products.update returns {\"success\": true}; read the section back to confirm what was stored.",
		},
	}
}
