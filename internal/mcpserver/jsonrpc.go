// Package mcpserver exposes the Fastwork seller tools over the Model Context
// Protocol on stdio, so AI agents can read and act on orders, services,
// withdrawals, stats, chat, and presence.
package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// Protocol constants.
const (
	protocolVersion = "2024-11-05"
	jsonRPCVersion  = "2.0"
)

// JSON-RPC error codes used by the server.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("jsonrpc %d: %s", e.Code, e.Message) }

// Transport reads and writes newline-delimited JSON-RPC messages.
type Transport struct {
	reader *bufio.Reader
	writer io.Writer
	mu     sync.Mutex
}

// NewTransport wraps stdio streams.
func NewTransport(r io.Reader, w io.Writer) *Transport {
	return &Transport{reader: bufio.NewReaderSize(bufio.NewReader(r), 1<<20), writer: w}
}

// Read returns the next request. io.EOF signals a closed client.
func (t *Transport) Read() (*request, error) {
	for {
		line, err := t.reader.ReadBytes('\n')
		if err != nil {
			if len(line) == 0 {
				return nil, err
			}
		}
		if len(trimSpace(line)) == 0 {
			if err != nil {
				return nil, err
			}
			continue
		}
		var req request
		if jsonErr := json.Unmarshal(line, &req); jsonErr != nil {
			return nil, &rpcError{Code: codeParseError, Message: "invalid JSON: " + jsonErr.Error()}
		}
		if req.JSONRPC != jsonRPCVersion {
			return nil, &rpcError{Code: codeInvalidRequest, Message: "unsupported jsonrpc version"}
		}
		return &req, nil
	}
}

// Write sends one message.
func (t *Transport) Write(msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	data = append(data, '\n')

	t.mu.Lock()
	defer t.mu.Unlock()
	_, err = t.writer.Write(data)
	return err
}

func trimSpace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
}

// Serve runs the request loop until the transport closes or ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	defer s.Close()

	for {
		if ctx.Err() != nil {
			return nil
		}
		req, err := s.transport.Read()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			var rpcErr *rpcError
			if errors.As(err, &rpcErr) {
				_ = s.transport.Write(response{JSONRPC: jsonRPCVersion, Error: rpcErr})
				continue
			}
			return err
		}

		result, handleErr := s.handle(ctx, req)
		if req.ID == nil {
			// Notification: no response is expected.
			continue
		}
		resp := response{JSONRPC: jsonRPCVersion, ID: req.ID}
		if handleErr != nil {
			var rpcErr *rpcError
			if !errors.As(handleErr, &rpcErr) {
				rpcErr = &rpcError{Code: codeInternalError, Message: handleErr.Error()}
			}
			resp.Error = rpcErr
		} else {
			resp.Result = result
		}
		if err := s.transport.Write(resp); err != nil {
			return err
		}
	}
}

func (s *Server) handle(ctx context.Context, req *request) (any, error) {
	switch req.Method {
	case "initialize":
		return map[string]any{
			"protocolVersion": protocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "fastworks-mcp",
				"version": s.version,
			},
			"instructions": serverInstructions,
		}, nil
	case "notifications/initialized", "initialized", "notifications/cancelled":
		return map[string]any{}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": s.toolSchemas()}, nil
	case "tools/call":
		return s.callTool(ctx, req.Params)
	case "resources/list":
		return map[string]any{"resources": []any{}}, nil
	case "prompts/list":
		return map[string]any{"prompts": []any{}}, nil
	default:
		return nil, &rpcError{Code: codeMethodNotFound, Message: "unknown method " + req.Method}
	}
}

const serverInstructions = `Fastwork seller automation. Use fastwork_whoami first to confirm the session.
Orders: fastwork_orders_list (status "selling" for active work, "approval" for delivery awaiting buyer approval).
Services: fastwork_services_list to see what exists, then fastwork_service_get / fastwork_service_update to edit.
New service flow: fastwork_service_create_draft -> fastwork_service_upload_media -> fastwork_service_update
(title, description, category_id, subcategory_id, base_price, images, packages) -> fastwork_service_submit.
fastwork_service_delete is irreversible and needs confirm=true plus explicit user approval.
Chat: fastwork_chat_rooms then fastwork_chat_messages, reply with fastwork_chat_send, clear badges with fastwork_chat_mark_read.
Attachments: fastwork_chat_send_image and fastwork_chat_send_file upload and post in one call; fastwork_chat_media_list browses shared media.
Realtime: fastwork_chat_events drains buffered socket events (new messages, order updates).
Orders in chat: fastwork_order_get / fastwork_order_list for context, fastwork_order_works to see what was already delivered,
fastwork_order_submit_work to send progress or final deliverables, fastwork_order_review_buyer after completion.
Proposals: fastwork_quotation_schema first, then fastwork_quotation_create (fastwork_quotation_cancel withdraws it).
Buyer-side actions such as accepting a quotation or approving work cannot be done from a seller session.
Money: fastwork_wallet, fastwork_withdrawals_list, fastwork_withdrawal_details.
Performance: fastwork_seller_stats, fastwork_income_monthly, fastwork_product_performance, fastwork_service_stats.
Jobboard: fastwork_jobboard_jobs (open_only=true hides jobs already bid on), fastwork_jobboard_job for the brief,
fastwork_jobboard_job_offers to see competing bids, fastwork_jobboard_quota before bidding, then
fastwork_jobboard_bid_schema and fastwork_jobboard_bid. Track with fastwork_jobboard_my_bids.
Rewards: fastwork_rewards_points, fastwork_rewards_missions, fastwork_rewards_claim (no mission_id claims everything
claimable), fastwork_rewards_catalog and fastwork_rewards_redeem to spend points.
Presence: fastwork_presence_ping records the daily online check-in.
Anything not covered: fastwork_api_call with an explicit method, base, and path.`
