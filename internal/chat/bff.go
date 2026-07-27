package chat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultBFFBase is the chat web app backend. Unlike chat-api it authenticates
// with the accessToken cookie, and it rejects form-like POSTs without a
// same-origin Origin header (SvelteKit CSRF protection).
const DefaultBFFBase = "https://chat.fastwork.id/api"

// maxChatUploadBytes caps a single chat attachment (25 MiB).
const maxChatUploadBytes = 25 << 20

// BFF operations used by this client, named as in the chat web app.
const (
	opUploadChatImage        = "upload/upload.chatImage"
	opUploadChatFile         = "upload/upload.chatFile"
	opOrderGetForChat        = "v1/orders.getForChat"
	opOrdersListForChat      = "v1/orders.listForChat"
	opOrdersList             = "v1/orders.list"
	opOrdersCreateInquiry    = "v1/orders.createInquiry"
	opOrderSubmitWork        = "v1/orders.submitWork"
	opOrderListSubmitWorks   = "v1/orders.listSubmitWorks"
	opOrderCreateQuotation   = "order/order.createQuotation"
	opOrderCancelQuotation   = "order/order.cancelQuotation"
	opOrderMilestoneQuotes   = "order/order.getMilestoneQuotations"
	opOrderMilestoneDetail   = "order/order.getMilestoneDetail"
	opOrderContinueMilestone = "order/order.continueNextMilestone"
	opQuotationTemplateList  = "v1/quotationTemplates.list"
	opReviewSubmitBuyer      = "review/review.submitSellerReviewBuyer"
	opRoomsListMedia         = "linkshell/rooms.listMedia"
	opRoomsListFile          = "linkshell/rooms.listFile"
	opRoomsSearch            = "linkshell/search.query"
)

// BFF talks to the chat web app backend with cookie authentication.
type BFF struct {
	base      string
	origin    string
	userAgent string
	http      *http.Client
	tokens    TokenSource
}

// NewBFF builds a chat BFF client. An empty base uses DefaultBFFBase, which can
// also be overridden with FASTWORK_CHAT_BFF_BASE.
func NewBFF(cfg Config, tokens TokenSource) (*BFF, error) {
	if tokens == nil {
		return nil, errors.New("chat bff: nil token source")
	}
	base := envOr("FASTWORK_CHAT_BFF_BASE", DefaultBFFBase)
	origin := strings.TrimSuffix(cfg.Referer, "/")
	if origin == "" {
		origin = strings.TrimSuffix(DefaultReferer, "/")
	}
	if u, err := url.Parse(base); err == nil && u.Scheme != "" {
		origin = u.Scheme + "://" + u.Host
	}
	client := &http.Client{Timeout: cfg.Timeout}
	if cfg.Timeout <= 0 {
		client.Timeout = DefaultConfig().Timeout
	}
	return &BFF{base: base, origin: origin, userAgent: cfg.UserAgent, http: client, tokens: tokens}, nil
}

// Base returns the effective BFF base URL.
func (b *BFF) Base() string { return b.base }

// Call posts a JSON body to a BFF operation and decodes data into out.
// Pass out as *json.RawMessage to keep the payload untyped.
func (b *BFF) Call(ctx context.Context, op string, body any, out any) error {
	payload, err := json.Marshal(orEmptyObject(body))
	if err != nil {
		return fmt.Errorf("chat bff %s: encode: %w", op, err)
	}
	raw, err := b.do(ctx, op, nil, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("chat bff %s: decode: %w", op, err)
	}
	if len(envelope.Data) == 0 {
		envelope.Data = raw
	}
	if err := json.Unmarshal(envelope.Data, out); err != nil {
		return fmt.Errorf("chat bff %s: decode data: %w", op, err)
	}
	return nil
}

func (b *BFF) do(ctx context.Context, op string, query url.Values, contentType string, body io.Reader) ([]byte, error) {
	target := strings.TrimSuffix(b.base, "/") + "/" + strings.TrimPrefix(op, "/")
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, body)
	if err != nil {
		return nil, fmt.Errorf("chat bff %s: build request: %w", op, err)
	}
	token := b.tokens.AccessToken()
	if token == "" {
		return nil, errors.New("chat bff: no access token; run `fastworks login`")
	}
	req.Header.Set("content-type", contentType)
	req.Header.Set("accept", "application/json, text/plain, */*")
	// The BFF authenticates with the cookie, and SvelteKit refuses form-like
	// POSTs unless Origin matches the app.
	req.Header.Set("origin", b.origin)
	req.Header.Set("referer", b.origin+"/")
	req.Header.Set("cookie", AccessTokenCookie+"="+token)
	if b.userAgent != "" {
		req.Header.Set("user-agent", b.userAgent)
	}

	resp, err := b.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("chat bff %s: %w", op, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("chat bff %s: read response: %w", op, err)
	}
	if resp.StatusCode >= 400 {
		apiErr := &APIError{StatusCode: resp.StatusCode, Op: op, Body: string(raw)}
		var envelope struct {
			Errors APIError `json:"errors"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			apiErr.Code = envelope.Errors.Code
			apiErr.Detail = envelope.Errors.Detail
		}
		return nil, apiErr
	}
	return raw, nil
}

// ImageUpload is the result of uploading a chat image.
type ImageUpload struct {
	ImageURL           string `json:"image_url"`
	ImageObjectKey     string `json:"image_object_key"`
	ThumbnailURL       string `json:"thumbnail_url"`
	ThumbnailObjectKey string `json:"thumbnail_object_key"`
}

// FileUpload is the result of uploading a chat file.
type FileUpload struct {
	ID            string `json:"id"`
	FileURL       string `json:"file_url"`
	FileObjectKey string `json:"file_object_key"`
}

// UploadImage stores an image for a room and returns its object keys. Uploading
// does not post a message; follow with Socket.SendImage.
func (b *BFF) UploadImage(ctx context.Context, roomID, fileName, contentType string, data []byte) (*ImageUpload, error) {
	raw, err := b.upload(ctx, opUploadChatImage, roomID, fileName, contentType, data)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data ImageUpload `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("chat upload image: decode: %w", err)
	}
	if envelope.Data.ImageObjectKey == "" {
		return nil, fmt.Errorf("chat upload image: response had no image_object_key: %s", truncate(string(raw), 200))
	}
	return &envelope.Data, nil
}

// UploadFile stores a file for a room and returns its object key. Uploading does
// not post a message; follow with Socket.SendFile.
func (b *BFF) UploadFile(ctx context.Context, roomID, fileName, contentType string, data []byte) (*FileUpload, error) {
	raw, err := b.upload(ctx, opUploadChatFile, roomID, fileName, contentType, data)
	if err != nil {
		return nil, err
	}
	var envelope struct {
		Data FileUpload `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("chat upload file: decode: %w", err)
	}
	if envelope.Data.FileObjectKey == "" {
		return nil, fmt.Errorf("chat upload file: response had no file_object_key: %s", truncate(string(raw), 200))
	}
	return &envelope.Data, nil
}

func (b *BFF) upload(ctx context.Context, op, roomID, fileName, contentType string, data []byte) ([]byte, error) {
	switch {
	case roomID == "":
		return nil, errors.New("chat upload: room id is required")
	case fileName == "":
		return nil, errors.New("chat upload: file name is required")
	case len(data) == 0:
		return nil, errors.New("chat upload: file is empty")
	case len(data) > maxChatUploadBytes:
		return nil, fmt.Errorf("chat upload: file is %d bytes, limit is %d", len(data), maxChatUploadBytes)
	}
	if contentType == "" {
		contentType = ContentTypeFor(fileName)
	}
	query := url.Values{"room_id": {roomID}, "file_name": {fileName}}
	return b.do(ctx, op, query, contentType, bytes.NewReader(data))
}

// ContentTypeFor guesses a content type from a file name.
func ContentTypeFor(fileName string) string {
	if ct := mime.TypeByExtension(strings.ToLower(filepath.Ext(fileName))); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// WorkFile is one deliverable attached to a work submission. Uploaded files use
// the object key from UploadFile; plain links only need URL.
type WorkFile struct {
	URL      string `json:"url"`
	FileName string `json:"file_name,omitempty"`
	FileType string `json:"file_type,omitempty"`
	Size     int    `json:"size,omitempty"`
}

// SubmitWork sends progress or final deliverables for an order. order_code is
// the display code shown in chat, for example SOD105EI.
func (b *BFF) SubmitWork(ctx context.Context, orderCode string, files []WorkFile) (json.RawMessage, error) {
	if orderCode == "" {
		return nil, errors.New("submit work: order code is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderSubmitWork, map[string]any{
		"order_code": orderCode,
		"files":      files,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SubmittedWorks lists previous work submissions for an order.
func (b *BFF) SubmittedWorks(ctx context.Context, orderID string) (json.RawMessage, error) {
	if orderID == "" {
		return nil, errors.New("submitted works: order id is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderListSubmitWorks, map[string]any{"order_id": orderID}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// OrderRef identifies an order by id or display code.
type OrderRef struct {
	OrderID   string
	OrderCode string
}

// Order fetches the chat view of an order: status, buyer, quotations, payment.
func (b *BFF) Order(ctx context.Context, ref OrderRef) (json.RawMessage, error) {
	body := map[string]any{}
	switch {
	case ref.OrderCode != "":
		body["order_code"] = ref.OrderCode
	case ref.OrderID != "":
		body["order_id"] = ref.OrderID
	default:
		return nil, errors.New("order: provide order id or order code")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderGetForChat, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// OrdersForCounterparty lists orders shared with one buyer.
func (b *BFF) OrdersForCounterparty(ctx context.Context, counterpartyUserID string) (json.RawMessage, error) {
	if counterpartyUserID == "" {
		return nil, errors.New("orders for chat: counterparty user id is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrdersListForChat, map[string]any{"counterparty_user_id": counterpartyUserID}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Orders lists orders with arbitrary filters accepted by v1/orders.list.
func (b *BFF) Orders(ctx context.Context, filters map[string]any) (json.RawMessage, error) {
	var out json.RawMessage
	if err := b.Call(ctx, opOrdersList, orEmptyObject(filters), &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Quotation is one proposal line inside a quotation payload.
type Quotation struct {
	Name         *string `json:"name"`
	Description  string  `json:"description"`
	Deliverables string  `json:"deliverables"`
	DeliveryTime int     `json:"delivery_time"`
	EditableTime int     `json:"editable_time"`
	Editables    string  `json:"editables"`
	StartingDate string  `json:"starting_date"`
	EndDate      string  `json:"end_date"`
	Price        float64 `json:"price"`
	Remark       string  `json:"remark"`
}

// QuotationPayload is the proposal sent to a buyer. Type is SINGLE for one
// quotation or MILESTONE for a staged proposal.
type QuotationPayload struct {
	HiringType  string      `json:"hiring_type"`
	Type        string      `json:"type"`
	WHTDeducted bool        `json:"wht_deducted"`
	Quotations  []Quotation `json:"quotations"`
}

// CreateQuotation sends a proposal for an existing order (inquiry).
func (b *BFF) CreateQuotation(ctx context.Context, orderID string, payload QuotationPayload) (json.RawMessage, error) {
	if orderID == "" {
		return nil, errors.New("create quotation: order id is required")
	}
	if len(payload.Quotations) == 0 {
		return nil, errors.New("create quotation: at least one quotation line is required")
	}
	if payload.HiringType == "" {
		payload.HiringType = "individual"
	}
	if payload.Type == "" {
		payload.Type = "SINGLE"
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderCreateQuotation, map[string]any{
		"order_id": orderID,
		"payload":  payload,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CancelQuotation withdraws the quotation currently attached to an order.
func (b *BFF) CancelQuotation(ctx context.Context, orderID string) (json.RawMessage, error) {
	if orderID == "" {
		return nil, errors.New("cancel quotation: order id is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderCancelQuotation, map[string]any{"order_id": orderID}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MilestoneQuotations lists the quotations of a milestone order.
func (b *BFF) MilestoneQuotations(ctx context.Context, masterOrderID string) (json.RawMessage, error) {
	if masterOrderID == "" {
		return nil, errors.New("milestone quotations: master order id is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderMilestoneQuotes, map[string]any{"master_order_id": masterOrderID}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MilestoneDetail fetches one milestone of a staged order.
func (b *BFF) MilestoneDetail(ctx context.Context, orderID string) (json.RawMessage, error) {
	if orderID == "" {
		return nil, errors.New("milestone detail: order id is required")
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrderMilestoneDetail, map[string]any{"order_id": orderID}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateInquiry opens an order shell for a buyer, which a quotation can then
// attach to. Source mirrors the web app, for example rehire_seller.
func (b *BFF) CreateInquiry(ctx context.Context, productID, counterpartyUserID, source string) (json.RawMessage, error) {
	if productID == "" || counterpartyUserID == "" {
		return nil, errors.New("create inquiry: product id and counterparty user id are required")
	}
	if source == "" {
		source = "rehire_seller"
	}
	var out json.RawMessage
	if err := b.Call(ctx, opOrdersCreateInquiry, map[string]any{
		"product_id":           productID,
		"counterparty_user_id": counterpartyUserID,
		"source":               source,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// QuotationTemplates lists saved quotation templates.
func (b *BFF) QuotationTemplates(ctx context.Context) (json.RawMessage, error) {
	var out json.RawMessage
	if err := b.Call(ctx, opQuotationTemplateList, map[string]any{}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// BuyerReview is the seller's review of a buyer after an order.
type BuyerReview struct {
	Rating      int     `json:"rating"`
	Description *string `json:"description,omitempty"`
	NPSScore    int     `json:"-"`
	NPSComment  *string `json:"-"`
}

// ReviewBuyer submits the seller's rating of a buyer.
func (b *BFF) ReviewBuyer(ctx context.Context, orderID string, review BuyerReview) (json.RawMessage, error) {
	if orderID == "" {
		return nil, errors.New("review buyer: order id is required")
	}
	if review.Rating < 1 || review.Rating > 5 {
		return nil, errors.New("review buyer: rating must be between 1 and 5")
	}
	payload := map[string]any{
		"rating": review.Rating,
		"nps_score": map[string]any{
			"score":       review.NPSScore,
			"description": review.NPSComment,
		},
	}
	if review.Description != nil {
		payload["description"] = *review.Description
	}
	var out json.RawMessage
	if err := b.Call(ctx, opReviewSubmitBuyer, map[string]any{
		"order_id": orderID,
		"payload":  payload,
	}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RoomMedia lists images shared in a room.
func (b *BFF) RoomMedia(ctx context.Context, roomID string, limit int) (json.RawMessage, error) {
	return b.roomAssets(ctx, opRoomsListMedia, roomID, limit)
}

// RoomFiles lists files shared in a room.
func (b *BFF) RoomFiles(ctx context.Context, roomID string, limit int) (json.RawMessage, error) {
	return b.roomAssets(ctx, opRoomsListFile, roomID, limit)
}

func (b *BFF) roomAssets(ctx context.Context, op, roomID string, limit int) (json.RawMessage, error) {
	if roomID == "" {
		return nil, errors.New("room assets: room id is required")
	}
	if limit <= 0 {
		limit = 20
	}
	var out json.RawMessage
	if err := b.Call(ctx, op, map[string]any{"room_id": roomID, "limit": limit}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SearchMessages searches message text inside a room.
func (b *BFF) SearchMessages(ctx context.Context, roomID, query string, limit int) (json.RawMessage, error) {
	if roomID == "" || query == "" {
		return nil, errors.New("search messages: room id and query are required")
	}
	if limit <= 0 {
		limit = 20
	}
	var out json.RawMessage
	if err := b.Call(ctx, opRoomsSearch, map[string]any{"room_id": roomID, "query": query, "limit": limit}, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func orEmptyObject(body any) any {
	if body == nil {
		return map[string]any{}
	}
	return body
}

// NewGalleryID returns a random identifier used to group images sent together.
func NewGalleryID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("gallery id: %w", err)
	}
	buf[6] = (buf[6] & 0x0f) | 0x40
	buf[8] = (buf[8] & 0x3f) | 0x80
	h := hex.EncodeToString(buf[:])
	return strings.Join([]string{h[0:8], h[8:12], h[12:16], h[16:20], h[20:32]}, "-"), nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…"
}

// SizeString renders a byte count for CLI output.
func SizeString(n int) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	default:
		return strconv.Itoa(n) + " B"
	}
}

// QuotationSchema documents the proposal payload for agents, matching what the
// chat web app sends to order.createQuotation.
func QuotationSchema() map[string]any {
	return map[string]any{
		"endpoint": "POST chat.fastwork.id/api/order/order.createQuotation {order_id, payload}",
		"payload": map[string]any{
			"hiring_type":  `"individual", "company", or "company_in_wht" (Thai withholding tax)`,
			"type":         `"SINGLE" for one quotation, "MILESTONE" for staged work`,
			"wht_deducted": "true only when hiring_type is company_in_wht",
			"quotations":   "array of quotation lines; MILESTONE sends one line per stage",
		},
		"quotation_line": map[string]any{
			"name":          "stage name, null for a single quotation",
			"description":   "what the work covers, required by the form (use \"-\" when empty)",
			"deliverables":  "what the buyer receives; the form falls back to the product title",
			"delivery_time": "working days, computed as end_date - starting_date + 1",
			"editable_time": "number of revisions, 0 for none",
			"editables":     "what can be revised, empty string when editable_time is 0",
			"starting_date": "YYYY-MM-DD",
			"end_date":      "YYYY-MM-DD",
			"price":         "amount in IDR",
			"remark":        "optional note to the buyer",
		},
		"workflow": []string{
			"Read the order with orders.getForChat to confirm status, buyer, and any existing quotation.",
			"For a new buyer without an order, open one with v1/orders.createInquiry {product_id, counterparty_user_id, source}.",
			"Send the proposal with order.createQuotation; the buyer sees it as a quotation message in chat.",
			"Withdraw with order.cancelQuotation {order_id} if terms change before the buyer pays.",
			"The buyer accepts and pays; acceptance is a buyer-side action and cannot be done from a seller session.",
		},
		"after_acceptance": []string{
			"Send progress or deliverables with v1/orders.submitWork {order_code, files}.",
			"files entries are either {url} for a link or {file_name, file_type, size, url} using the object key from upload.chatFile.",
			"The buyer approves with v1/orders.approve; approval is buyer-side.",
			"Review the buyer afterwards with review.submitSellerReviewBuyer {order_id, payload{rating, description, nps_score}}.",
		},
	}
}
