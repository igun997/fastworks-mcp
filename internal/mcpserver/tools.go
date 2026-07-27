package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/igun997/fastworks-mcp/internal/chat"
	"github.com/igun997/fastworks-mcp/internal/fastwork"
	"github.com/igun997/fastworks-mcp/internal/jobboard"
)

type toolHandler func(ctx context.Context, s *Server, args map[string]any) (any, error)

type tool struct {
	Name        string
	Description string
	Schema      map[string]any
	Handler     toolHandler
	// SkipSession is set for tools that must work without a valid session.
	SkipSession bool
}

func obj(props map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		schema["required"] = required
	} else {
		schema["properties"] = props
	}
	return schema
}

func str(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any  { return map[string]any{"type": "integer", "description": desc} }
func flag(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }

func tools() []tool {
	return []tool{
		{
			Name:        "fastwork_whoami",
			Description: "Show the authenticated Fastwork seller profile and session state.",
			Schema:      obj(map[string]any{}),
			SkipSession: true,
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				sess := s.client.Session()
				payload := map[string]any{
					"profile":          sess.Profile,
					"session_file":     s.store.Path(),
					"user_id":          sess.UserID,
					"email":            sess.Email,
					"username":         sess.Username,
					"token_expires_at": sess.TokenExpiresAt,
					"token_valid":      sess.Valid(time.Now()),
					"realtime":         s.socketReady(),
				}
				user, err := s.client.EnsureSession(ctx)
				if err != nil {
					payload["error"] = err.Error()
					return payload, nil
				}
				payload["user"] = user
				return payload, nil
			},
		},
		{
			Name:        "fastwork_orders_list",
			Description: "List seller orders. status: \"selling\" for active orders, \"approval\" for deliveries awaiting buyer approval, or a numeric status.",
			Schema: obj(map[string]any{
				"status": str("selling (default), approval, or numeric status"),
				"page":   num("page number, default 1"),
				"limit":  num("page size, default 10"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				status, err := fastwork.ParseOrderStatus(argString(args, "status"))
				if err != nil {
					return nil, err
				}
				return s.client.MyOrders(ctx, "", fastwork.OrderListOptions{
					Status:   status,
					Page:     argInt(args, "page", 1),
					PageSize: argInt(args, "limit", 10),
				})
			},
		},
		{
			Name:        "fastwork_services_list",
			Description: "List the seller's own services (products) with status and visibility.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				data, err := s.client.MyServices(ctx)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_service_stats",
			Description: "Performance counters for one service. Set monthly=true for the month-by-month series.",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"monthly":    flag("return the monthly series instead of totals"),
			}, "product_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				productID := argString(args, "product_id")
				if argBool(args, "monthly") {
					data, err := s.client.ProductMonthlyStats(ctx, productID)
					return rawOrNull(data), err
				}
				data, err := s.client.ProductStats(ctx, productID)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_service_get",
			Description: "Read one section of a service: basic (title, price, category), packages, media, metadata, or detail.",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"section":    str("basic (default), packages, media, metadata, or detail"),
			}, "product_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				section, err := fastwork.ParseProductSection(argString(args, "section"))
				if err != nil {
					return nil, err
				}
				data, err := s.client.ProductSection(ctx, argString(args, "product_id"), section)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_service_create_draft",
			Description: "Create an empty draft service and return its product_id. The draft holds one product slot until submitted or deleted.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				data, err := s.client.CreateProductDraft(ctx)
				return rawOrNull(data), err
			},
		},
		{
			Name: "fastwork_service_update",
			Description: "Patch service fields. Send only the keys you want to change, e.g. title, description, base_price, " +
				"category_id, subcategory_id, images (array of {url, thumbnail_url, caption}), packages (array of " +
				"{name, price, active, description, delivery_times, revision_times, is_revision_times_unlimited, deliverables}).",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"patch":      map[string]any{"type": "object", "description": "fields to change"},
			}, "product_id", "patch"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				patch, ok := args["patch"].(map[string]any)
				if !ok {
					return nil, fmt.Errorf("patch must be an object of service fields")
				}
				payload := make(map[string]any, len(patch)+1)
				for key, value := range patch {
					payload[key] = value
				}
				payload["product_id"] = argString(args, "product_id")
				data, err := s.client.UpdateProduct(ctx, payload)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_service_submit",
			Description: "Submit a draft service for Fastwork review.",
			Schema:      obj(map[string]any{"product_id": str("service/product id")}, "product_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.client.SubmitProduct(ctx, argString(args, "product_id"))
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_service_set_visible",
			Description: "Show or hide an approved service in Fastwork search results.",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"show":       flag("true shows the service, false hides it"),
			}, "product_id", "show"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				productID := argString(args, "product_id")
				show := argBool(args, "show")
				if err := s.client.SetProductVisible(ctx, productID, show); err != nil {
					return nil, err
				}
				return map[string]any{"product_id": productID, "show": show}, nil
			},
		},
		{
			Name: "fastwork_service_delete",
			Description: "Permanently remove a service, including any live listing. Irreversible through the API, " +
				"so confirm must be true and the user must have asked for the deletion explicitly.",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"confirm":    flag("must be true to proceed"),
			}, "product_id", "confirm"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if !argBool(args, "confirm") {
					return nil, fmt.Errorf("refusing to delete: set confirm=true only after the user approves removing this service")
				}
				productID := argString(args, "product_id")
				if err := s.client.RemoveProduct(ctx, productID); err != nil {
					return nil, err
				}
				return map[string]any{"product_id": productID, "removed": true}, nil
			},
		},
		{
			Name:        "fastwork_service_auto_message",
			Description: "Set or disable the automatic first reply buyers receive for a service.",
			Schema: obj(map[string]any{
				"product_id": str("service/product id"),
				"message":    str("auto reply text"),
				"enable":     flag("enable the auto reply, default true"),
			}, "product_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				productID := argString(args, "product_id")
				enable := true
				if _, ok := args["enable"]; ok {
					enable = argBool(args, "enable")
				}
				if err := s.client.UpdateAutoMessage(ctx, productID, argString(args, "message"), enable); err != nil {
					return nil, err
				}
				return map[string]any{"product_id": productID, "enabled": enable}, nil
			},
		},
		{
			Name: "fastwork_service_upload_media",
			Description: "Upload an image or video for a service album. Provide file_path (local file) or content_base64. " +
				"Returns url and thumbnail_url; attach them with fastwork_service_update images.",
			Schema: obj(map[string]any{
				"product_id":     str("service/product id"),
				"file_path":      str("local path to the media file"),
				"content_base64": str("base64 encoded file content, alternative to file_path"),
				"file_name":      str("file name sent to Fastwork, required with content_base64"),
				"content_type":   str("override the content type, e.g. image/jpeg"),
			}, "product_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				productID := argString(args, "product_id")
				fileName := argString(args, "file_name")

				var payload []byte
				switch {
				case argString(args, "file_path") != "":
					path := argString(args, "file_path")
					data, err := os.ReadFile(path)
					if err != nil {
						return nil, fmt.Errorf("read upload file: %w", err)
					}
					payload = data
					if fileName == "" {
						fileName = filepath.Base(path)
					}
				case argString(args, "content_base64") != "":
					data, err := base64.StdEncoding.DecodeString(argString(args, "content_base64"))
					if err != nil {
						return nil, fmt.Errorf("decode content_base64: %w", err)
					}
					payload = data
				default:
					return nil, fmt.Errorf("provide file_path or content_base64")
				}

				result, err := s.client.UploadProductMedia(ctx, productID, fileName, argString(args, "content_type"), payload)
				if err != nil {
					return nil, err
				}
				return decodeBody(result), nil
			},
		},
		{
			Name: "fastwork_service_schema",
			Description: "Exact writable fields of a service, their types, section, limits, validation rules, and the create-to-submit " +
				"workflow. Call this before building a fastwork_service_update patch.",
			Schema:      obj(map[string]any{}),
			SkipSession: true,
			Handler: func(_ context.Context, _ *Server, _ map[string]any) (any, error) {
				return fastwork.ProductSchema(), nil
			},
		},
		{
			Name:        "fastwork_categories_list",
			Description: "List Fastwork categories with subcategory ids and minimum prices, for setting category_id and subcategory_id.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				data, err := s.client.Categories(ctx)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_seller_stats",
			Description: "Seller scorecard: rating, response time, and weekly online check-ins.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				stats, err := s.client.BehaviorStats(ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{
					"display_name":        stats.DisplayName,
					"rating":              stats.Rating,
					"response_time":       stats.ResponseTime,
					"weekly_online_stats": stats.WeeklyOnlineStats,
				}, nil
			},
		},
		{
			Name:        "fastwork_income_monthly",
			Description: "Monthly completed orders and seller earnings series.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				return s.client.MonthlyIncome(ctx)
			},
		},
		{
			Name:        "fastwork_product_performance",
			Description: "Aggregated per-product views, inquiries, payments, and earnings by month.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				data, err := s.client.ProductMonthlyOverview(ctx)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_wallet",
			Description: "Available credits, pending withdrawal amount, and payout bank accounts.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				return s.client.Wallet(ctx)
			},
		},
		{
			Name:        "fastwork_withdrawals_list",
			Description: "List withdrawals for a month. Defaults to the current month.",
			Schema: obj(map[string]any{
				"month": num("month 1-12"),
				"year":  num("four digit year"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				return s.client.Withdrawals(ctx, argInt(args, "month", 0), argInt(args, "year", 0))
			},
		},
		{
			Name:        "fastwork_withdrawal_details",
			Description: "Line items that make up one withdrawal.",
			Schema:      obj(map[string]any{"id": str("withdrawal id")}, "id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.client.WithdrawalDetails(ctx, argString(args, "id"))
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_chat_rooms",
			Description: "List chat rooms ordered by latest activity, with unread counts and order codes.",
			Schema: obj(map[string]any{
				"limit":       num("rooms per page, default 25"),
				"unread_only": flag("only rooms with unread messages"),
				"before":      str("room_ts cursor from a previous page"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				rooms, err := s.chat.ListRooms(ctx, chat.ListRoomsOptions{
					Limit:  argInt(args, "limit", 25),
					RoomTS: argString(args, "before"),
				})
				if err != nil {
					return nil, err
				}
				if argBool(args, "unread_only") {
					filtered := rooms[:0:0]
					for _, room := range rooms {
						if room.UnreadMessagesCount > 0 || room.UnreadCount > 0 {
							filtered = append(filtered, room)
						}
					}
					rooms = filtered
				}
				return rooms, nil
			},
		},
		{
			Name:        "fastwork_chat_room",
			Description: "Fetch one chat room with its order context. Provide any one identifier.",
			Schema: obj(map[string]any{
				"room_id":        str("room id"),
				"reference_code": str("room reference code from the chat URL"),
				"order_code":     str("display order code"),
				"order_id":       str("order id"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.chat.GetRoom(ctx, chat.RoomRef{
					RoomID:        argString(args, "room_id"),
					ReferenceCode: argString(args, "reference_code"),
					OrderCode:     argString(args, "order_code"),
					OrderID:       argString(args, "order_id"),
				})
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_chat_messages",
			Description: "Read chat history for a room. Use from + next to page forward from a message id.",
			Schema: obj(map[string]any{
				"room_id": str("room id"),
				"limit":   num("previous messages to load, default 30"),
				"next":    num("following messages to load when from is set"),
				"from":    str("cursor message id"),
			}, "room_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				return s.chat.ListMessages(ctx, argString(args, "room_id"), chat.ListMessagesOptions{
					PrevLimit: argInt(args, "limit", 30),
					NextLimit: argInt(args, "next", 0),
					MessageID: argString(args, "from"),
				})
			},
		},
		{
			Name:        "fastwork_chat_send",
			Description: "Send a chat message to a room over the realtime socket. This is visible to the buyer immediately.",
			Schema: obj(map[string]any{
				"room_id":      str("room id"),
				"message":      str("message text"),
				"message_type": str("message type, default text"),
				"reply_to":     str("parent message id when replying"),
			}, "room_id", "message"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				socket := s.socketRef()
				if socket == nil {
					return nil, fmt.Errorf("realtime socket is not running; start the server with --realtime")
				}
				reply, err := socket.SendMessage(ctx, chat.SendMessageInput{
					RoomID:          argString(args, "room_id"),
					Message:         argString(args, "message"),
					MessageType:     argString(args, "message_type"),
					ParentMessageID: argString(args, "reply_to"),
				})
				if err != nil {
					return nil, err
				}
				return rawOrNull(reply), nil
			},
		},
		{
			Name:        "fastwork_chat_mark_read",
			Description: "Clear the unread badge for a chat room.",
			Schema:      obj(map[string]any{"room_id": str("room id")}, "room_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				roomID := argString(args, "room_id")
				if err := s.chat.MarkRead(ctx, roomID); err != nil {
					return nil, err
				}
				return map[string]any{"room_id": roomID, "marked_read": true}, nil
			},
		},
		{
			Name:        "fastwork_chat_unsend",
			Description: "Retract a message that this account sent.",
			Schema:      obj(map[string]any{"message_id": str("message id")}, "message_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				messageID := argString(args, "message_id")
				if err := s.chat.Unsend(ctx, messageID); err != nil {
					return nil, err
				}
				return map[string]any{"message_id": messageID, "unsent": true}, nil
			},
		},
		{
			Name: "fastwork_chat_send_image",
			Description: "Upload an image and post it to a chat room. Provide file_path or content_base64. " +
				"Optional caption is sent as a follow-up text message. Visible to the buyer immediately.",
			Schema: obj(map[string]any{
				"room_id":        str("room id"),
				"file_path":      str("local image path"),
				"content_base64": str("base64 image content, alternative to file_path"),
				"file_name":      str("file name shown in chat, required with content_base64"),
				"caption":        str("optional text sent after the image"),
			}, "room_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				socket := s.socketRef()
				if socket == nil {
					return nil, fmt.Errorf("realtime socket is not running; start the server with --realtime")
				}
				roomID := argString(args, "room_id")
				payload, fileName, err := readToolFile(args)
				if err != nil {
					return nil, err
				}
				upload, err := s.bff.UploadImage(ctx, roomID, fileName, "", payload)
				if err != nil {
					return nil, err
				}
				reply, err := socket.SendImage(ctx, roomID, upload, fileName, "")
				if err != nil {
					return nil, err
				}
				result := map[string]any{"sent": true, "file_name": fileName, "url": upload.ImageObjectKey, "reply": decodeBody(reply)}
				if caption := argString(args, "caption"); caption != "" {
					if _, err := socket.SendMessage(ctx, chat.SendMessageInput{RoomID: roomID, Message: caption}); err != nil {
						return result, err
					}
					result["caption_sent"] = true
				}
				return result, nil
			},
		},
		{
			Name: "fastwork_chat_send_file",
			Description: "Upload a file and post it to a chat room. Provide file_path or content_base64. " +
				"Use this for progress documents, source archives, or invoices shared in chat.",
			Schema: obj(map[string]any{
				"room_id":        str("room id"),
				"file_path":      str("local file path"),
				"content_base64": str("base64 file content, alternative to file_path"),
				"file_name":      str("file name shown in chat, required with content_base64"),
				"content_type":   str("override the content type"),
				"caption":        str("optional text sent after the file"),
			}, "room_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				socket := s.socketRef()
				if socket == nil {
					return nil, fmt.Errorf("realtime socket is not running; start the server with --realtime")
				}
				roomID := argString(args, "room_id")
				payload, fileName, err := readToolFile(args)
				if err != nil {
					return nil, err
				}
				contentType := argString(args, "content_type")
				if contentType == "" {
					contentType = chat.ContentTypeFor(fileName)
				}
				upload, err := s.bff.UploadFile(ctx, roomID, fileName, contentType, payload)
				if err != nil {
					return nil, err
				}
				reply, err := socket.SendFile(ctx, roomID, upload, fileName, contentType, len(payload))
				if err != nil {
					return nil, err
				}
				result := map[string]any{"sent": true, "file_name": fileName, "url": upload.FileObjectKey, "reply": decodeBody(reply)}
				if caption := argString(args, "caption"); caption != "" {
					if _, err := socket.SendMessage(ctx, chat.SendMessageInput{RoomID: roomID, Message: caption}); err != nil {
						return result, err
					}
					result["caption_sent"] = true
				}
				return result, nil
			},
		},
		{
			Name:        "fastwork_chat_media_list",
			Description: "List images (default) or files shared in a chat room.",
			Schema: obj(map[string]any{
				"room_id": str("room id"),
				"limit":   num("maximum items, default 20"),
				"files":   flag("list files instead of images"),
			}, "room_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				roomID := argString(args, "room_id")
				limit := argInt(args, "limit", 20)
				if argBool(args, "files") {
					data, err := s.bff.RoomFiles(ctx, roomID, limit)
					return rawOrNull(data), err
				}
				data, err := s.bff.RoomMedia(ctx, roomID, limit)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_order_get",
			Description: "Chat view of one order: status, buyer, quotation, payment, deliverables. Accepts order_id or order_code.",
			Schema: obj(map[string]any{
				"order_id":   str("order id"),
				"order_code": str("display order code, e.g. SOD105EI"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.bff.Order(ctx, chat.OrderRef{
					OrderID:   argString(args, "order_id"),
					OrderCode: argString(args, "order_code"),
				})
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_order_list",
			Description: "List orders. Pass buyer_user_id for the orders shared with one buyer, or filters for the general list.",
			Schema: obj(map[string]any{
				"buyer_user_id": str("counterparty user id"),
				"filters":       map[string]any{"type": "object", "description": "filters for orders.list"},
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if buyer := argString(args, "buyer_user_id"); buyer != "" {
					data, err := s.bff.OrdersForCounterparty(ctx, buyer)
					return rawOrNull(data), err
				}
				filters, _ := args["filters"].(map[string]any)
				data, err := s.bff.Orders(ctx, filters)
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_order_works",
			Description: "List work already submitted for an order, newest first.",
			Schema:      obj(map[string]any{"order_id": str("order id")}, "order_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.bff.SubmittedWorks(ctx, argString(args, "order_id"))
				return rawOrNull(data), err
			},
		},
		{
			Name: "fastwork_order_submit_work",
			Description: "Send progress or final deliverables to the buyer for approval. links are shared as URLs; " +
				"files are uploaded first and need room_id. The buyer is notified immediately.",
			Schema: obj(map[string]any{
				"order_code": str("display order code, e.g. SOD105EI"),
				"room_id":    str("chat room id, required when sending files"),
				"links":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "URLs to attach"},
				"files": map[string]any{
					"type":        "array",
					"description": "files to upload, each {file_path or content_base64, file_name}",
					"items":       map[string]any{"type": "object"},
				},
			}, "order_code"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				orderCode := argString(args, "order_code")
				roomID := argString(args, "room_id")

				files := make([]chat.WorkFile, 0)
				for _, link := range argStrings(args, "links") {
					if link = strings.TrimSpace(link); link != "" {
						files = append(files, chat.WorkFile{URL: link})
					}
				}
				rawFiles, _ := args["files"].([]any)
				if len(rawFiles) > 0 && roomID == "" {
					return nil, fmt.Errorf("room_id is required when attaching files")
				}
				for _, item := range rawFiles {
					entry, ok := item.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("files entries must be objects with file_path or content_base64")
					}
					payload, fileName, err := readToolFile(entry)
					if err != nil {
						return nil, err
					}
					contentType := argString(entry, "content_type")
					if contentType == "" {
						contentType = chat.ContentTypeFor(fileName)
					}
					upload, err := s.bff.UploadFile(ctx, roomID, fileName, contentType, payload)
					if err != nil {
						return nil, err
					}
					files = append(files, chat.WorkFile{
						URL:      upload.FileObjectKey,
						FileName: fileName,
						FileType: contentType,
						Size:     len(payload),
					})
				}
				if len(files) == 0 {
					return nil, fmt.Errorf("provide at least one link or file")
				}

				data, err := s.bff.SubmitWork(ctx, orderCode, files)
				if err != nil {
					return nil, err
				}
				return map[string]any{"order_code": orderCode, "submitted": len(files), "response": decodeBody(data)}, nil
			},
		},
		{
			Name: "fastwork_quotation_create",
			Description: "Send a proposal (quotation) to a buyer. Use fastwork_quotation_schema for the payload shape. " +
				"Pass order_id for an existing inquiry, or product_id plus buyer_user_id to open one first.",
			Schema: obj(map[string]any{
				"order_id":      str("existing order/inquiry id"),
				"product_id":    str("service id, used with buyer_user_id to open an inquiry"),
				"buyer_user_id": str("buyer user id, used with product_id"),
				"payload":       map[string]any{"type": "object", "description": "quotation payload"},
			}, "payload"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				rawPayload, ok := args["payload"].(map[string]any)
				if !ok {
					return nil, fmt.Errorf("payload must be an object; call fastwork_quotation_schema for the shape")
				}
				encoded, err := json.Marshal(rawPayload)
				if err != nil {
					return nil, fmt.Errorf("encode payload: %w", err)
				}
				var payload chat.QuotationPayload
				if err := json.Unmarshal(encoded, &payload); err != nil {
					return nil, fmt.Errorf("decode payload: %w", err)
				}

				orderID := argString(args, "order_id")
				if orderID == "" {
					productID := argString(args, "product_id")
					buyerID := argString(args, "buyer_user_id")
					if productID == "" || buyerID == "" {
						return nil, fmt.Errorf("provide order_id, or product_id with buyer_user_id")
					}
					inquiry, err := s.bff.CreateInquiry(ctx, productID, buyerID, "")
					if err != nil {
						return nil, err
					}
					var created struct {
						ID string `json:"id"`
					}
					if err := json.Unmarshal(inquiry, &created); err != nil || created.ID == "" {
						return decodeBody(inquiry), fmt.Errorf("inquiry response had no order id")
					}
					orderID = created.ID
				}

				data, err := s.bff.CreateQuotation(ctx, orderID, payload)
				if err != nil {
					return nil, err
				}
				return map[string]any{"order_id": orderID, "sent": true, "response": decodeBody(data)}, nil
			},
		},
		{
			Name:        "fastwork_quotation_cancel",
			Description: "Withdraw the quotation attached to an order before the buyer pays.",
			Schema:      obj(map[string]any{"order_id": str("order id")}, "order_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				orderID := argString(args, "order_id")
				data, err := s.bff.CancelQuotation(ctx, orderID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"order_id": orderID, "cancelled": true, "response": decodeBody(data)}, nil
			},
		},
		{
			Name:        "fastwork_quotation_templates",
			Description: "List saved quotation templates to reuse as proposal starting points.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				data, err := s.bff.QuotationTemplates(ctx)
				return rawOrNull(data), err
			},
		},
		{
			Name: "fastwork_quotation_schema",
			Description: "Exact proposal (quotation) payload fields, the order flow around it, and what happens after " +
				"the buyer accepts. Call before fastwork_quotation_create.",
			Schema:      obj(map[string]any{}),
			SkipSession: true,
			Handler: func(_ context.Context, _ *Server, _ map[string]any) (any, error) {
				return chat.QuotationSchema(), nil
			},
		},
		{
			Name:        "fastwork_order_milestones",
			Description: "Milestone quotations of a staged order (master_order_id), or one milestone detail (order_id).",
			Schema: obj(map[string]any{
				"master_order_id": str("master order id"),
				"order_id":        str("milestone order id"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if orderID := argString(args, "order_id"); orderID != "" {
					data, err := s.bff.MilestoneDetail(ctx, orderID)
					return rawOrNull(data), err
				}
				data, err := s.bff.MilestoneQuotations(ctx, argString(args, "master_order_id"))
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_order_review_buyer",
			Description: "Submit the seller's review of a buyer after an order completes.",
			Schema: obj(map[string]any{
				"order_id":    str("order id"),
				"rating":      num("1 to 5"),
				"comment":     str("review comment"),
				"nps_score":   num("0 to 10"),
				"nps_comment": str("comment for the NPS answer"),
			}, "order_id", "rating"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				orderID := argString(args, "order_id")
				review := chat.BuyerReview{Rating: argInt(args, "rating", 0), NPSScore: argInt(args, "nps_score", 0)}
				if comment := argString(args, "comment"); comment != "" {
					review.Description = &comment
				}
				if npsComment := argString(args, "nps_comment"); npsComment != "" {
					review.NPSComment = &npsComment
				}
				data, err := s.bff.ReviewBuyer(ctx, orderID, review)
				if err != nil {
					return nil, err
				}
				return map[string]any{"order_id": orderID, "submitted": true, "response": decodeBody(data)}, nil
			},
		},
		{
			Name:        "fastwork_chat_unread",
			Description: "Total unread chat message count across all rooms.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				count, err := s.chat.UnreadCount(ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{"unread_messages_count": count}, nil
			},
		},
		{
			Name: "fastwork_chat_events",
			Description: "Drain buffered realtime events (new_message_received, message_updated, room_updated, " +
				"read_receive_updated, unread_messages_count_updated, order_updated). Set wait_seconds to block until an event arrives.",
			Schema: obj(map[string]any{
				"events":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "event names to keep, default all"},
				"limit":        num("maximum events to return, default 50"),
				"wait_seconds": num("block up to this many seconds when the buffer is empty"),
			}),
			SkipSession: true,
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if !s.socketReady() {
					return nil, fmt.Errorf("realtime socket is not running; start the server with --realtime")
				}
				filter := map[string]bool{}
				for _, name := range argStrings(args, "events") {
					filter[name] = true
				}
				limit := argInt(args, "limit", 50)
				wait := time.Duration(argInt(args, "wait_seconds", 0)) * time.Second

				deadline := time.Now().Add(wait)
				for {
					events := s.drainEvents(filter, limit)
					if len(events) > 0 || wait <= 0 || time.Now().After(deadline) {
						return map[string]any{"events": events, "count": len(events)}, nil
					}
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(500 * time.Millisecond):
					}
				}
			},
		},
		{
			Name:        "fastwork_notifications",
			Description: "Order and account notifications from the notification service.",
			Schema: obj(map[string]any{
				"limit":       num("maximum notifications, default 20"),
				"orders_only": flag("keep only order notifications"),
				"mark_seen":   flag("mark the feed as seen after reading"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				feed, err := s.client.Notifications(ctx)
				if err != nil {
					return nil, err
				}
				items := feed.List
				if argBool(args, "orders_only") {
					filtered := items[:0:0]
					for _, item := range items {
						if strings.EqualFold(item.ResourceType, "order") {
							filtered = append(filtered, item)
						}
					}
					items = filtered
				}
				if limit := argInt(args, "limit", 20); limit > 0 && len(items) > limit {
					items = items[len(items)-limit:]
				}
				if argBool(args, "mark_seen") {
					if err := s.client.MarkNotificationsSeen(ctx); err != nil {
						return nil, err
					}
				}
				return map[string]any{"notifications": items, "count": len(items)}, nil
			},
		},
		{
			Name:        "fastwork_jobboard_jobs",
			Description: "Browse jobboard postings, newest first. Set open_only to hide jobs you already bid on or posted yourself.",
			Schema: obj(map[string]any{
				"page":      num("page number, default 1"),
				"limit":     num("jobs per page, default 20"),
				"tag_id":    str("category id from fastwork_jobboard_tags"),
				"search":    str("keyword matched locally against title and description"),
				"kind":      str("standard (default) or enterprise"),
				"open_only": flag("hide jobs already bid on or owned"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				list, err := s.jobboard.ListJobs(ctx, jobboard.ListJobsOptions{
					Page:     argInt(args, "page", 1),
					PageSize: argInt(args, "limit", 20),
					TagID:    argString(args, "tag_id"),
					Search:   argString(args, "search"),
					Kind:     argString(args, "kind"),
				})
				if err != nil {
					return nil, err
				}
				jobs := list.Data
				if argBool(args, "open_only") {
					filtered := jobs[:0:0]
					for _, job := range jobs {
						if !job.AlreadyOffered && !job.IsOwner {
							filtered = append(filtered, job)
						}
					}
					jobs = filtered
				}
				return map[string]any{"jobs": jobs, "meta": list.Meta}, nil
			},
		},
		{
			Name:        "fastwork_jobboard_job",
			Description: "Full detail of one jobboard posting, including the brief and owner profile.",
			Schema:      obj(map[string]any{"job_id": str("job id")}, "job_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.jobboard.Job(ctx, argString(args, "job_id"))
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_jobboard_job_offers",
			Description: "Bids already placed on a job, useful for pricing against the competition.",
			Schema:      obj(map[string]any{"job_id": str("job id")}, "job_id"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, err := s.jobboard.JobOffers(ctx, argString(args, "job_id"))
				return rawOrNull(data), err
			},
		},
		{
			Name:        "fastwork_jobboard_quota",
			Description: "Remaining jobboard bid and job-post allowance.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				return s.jobboard.Quota(ctx)
			},
		},
		{
			Name:        "fastwork_jobboard_tags",
			Description: "Jobboard categories with their ids, for filtering job lists.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				return s.jobboard.Tags(ctx)
			},
		},
		{
			Name: "fastwork_jobboard_bid_schema",
			Description: "Exact bid payload fields, limits, and the browse-to-bid workflow for the jobboard. " +
				"Call before fastwork_jobboard_bid.",
			Schema:      obj(map[string]any{}),
			SkipSession: true,
			Handler: func(_ context.Context, _ *Server, _ map[string]any) (any, error) {
				return jobboard.BidSchema(), nil
			},
		},
		{
			Name: "fastwork_jobboard_bid",
			Description: "Place a bid on a jobboard posting. The job owner sees it immediately and it uses one bid " +
				"from the quota. description must be 100 to 2000 characters, and either brief_url or files is required.",
			Schema: obj(map[string]any{
				"job_id":       str("job id"),
				"product_id":   str("your service id to attach"),
				"description":  str("pitch text, 100 to 2000 characters"),
				"budget":       num("your price in IDR"),
				"working_days": num("delivery time in days"),
				"brief_url":    str("portfolio or proposal link"),
				"files": map[string]any{
					"type":        "array",
					"description": "attachments to upload, each {file_path or content_base64, file_name}",
					"items":       map[string]any{"type": "object"},
				},
				"dry_run": flag("validate and return the payload without sending"),
			}, "job_id", "description"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				jobID := argString(args, "job_id")
				offer := jobboard.Offer{
					ProductID:   argString(args, "product_id"),
					Description: argString(args, "description"),
					Budget:      float64(argInt(args, "budget", 0)),
					WorkingDays: argInt(args, "working_days", 0),
					BriefURL:    argString(args, "brief_url"),
				}
				dryRun := argBool(args, "dry_run")

				rawFiles, _ := args["files"].([]any)
				for _, item := range rawFiles {
					entry, ok := item.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("files entries must be objects with file_path or content_base64")
					}
					payload, fileName, err := readToolFile(entry)
					if err != nil {
						return nil, err
					}
					if dryRun {
						offer.BriefFiles = append(offer.BriefFiles, jobboard.BriefFile{URL: "<upload of " + fileName + ">"})
						continue
					}
					brief, err := s.jobboard.UploadBrief(ctx, jobID, fileName, chat.ContentTypeFor(fileName), payload)
					if err != nil {
						return nil, err
					}
					offer.BriefFiles = append(offer.BriefFiles, *brief)
				}

				if err := offer.Validate(); err != nil {
					return nil, err
				}
				if dryRun {
					return map[string]any{"job_id": jobID, "job_freelance_offer": offer, "dry_run": true}, nil
				}
				data, err := s.jobboard.CreateOffer(ctx, jobID, offer)
				if err != nil {
					return nil, err
				}
				return map[string]any{"job_id": jobID, "sent": true, "response": decodeBody(data)}, nil
			},
		},
		{
			Name:        "fastwork_jobboard_my_bids",
			Description: "Bids this account placed, with their status.",
			Schema: obj(map[string]any{
				"page":  num("page number, default 1"),
				"limit": num("bids per page, default 20"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				data, meta, err := s.jobboard.MyOffers(ctx, argInt(args, "page", 1), argInt(args, "limit", 20))
				if err != nil {
					return nil, err
				}
				return map[string]any{"bids": decodeBody(data), "meta": meta}, nil
			},
		},
		{
			Name: "fastwork_jobboard_bid_withdraw",
			Description: "Delete one of your bids. The job owner loses the proposal and it cannot be restored, " +
				"so confirm must be true.",
			Schema: obj(map[string]any{
				"offer_id": str("bid id from fastwork_jobboard_my_bids"),
				"confirm":  flag("must be true to proceed"),
			}, "offer_id", "confirm"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if !argBool(args, "confirm") {
					return nil, fmt.Errorf("refusing to withdraw: set confirm=true only after the user approves deleting this bid")
				}
				offerID := argString(args, "offer_id")
				if err := s.jobboard.DeleteOffer(ctx, offerID); err != nil {
					return nil, err
				}
				return map[string]any{"offer_id": offerID, "withdrawn": true}, nil
			},
		},
		{
			Name:        "fastwork_rewards_points",
			Description: "Fastwork Rewards point balance, cash value, and points expiring soon.",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				return s.rewards.Points(ctx)
			},
		},
		{
			Name:        "fastwork_rewards_missions",
			Description: "Point-earning missions with their claim state. Set open_only for the ones still claimable.",
			Schema:      obj(map[string]any{"open_only": flag("only unclaimed active missions")}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				missions, err := s.rewards.Missions(ctx)
				if err != nil {
					return nil, err
				}
				if argBool(args, "open_only") {
					filtered := missions[:0:0]
					for _, mission := range missions {
						if mission.Active && !mission.Claimed() {
							filtered = append(filtered, mission)
						}
					}
					missions = filtered
				}
				return missions, nil
			},
		},
		{
			Name: "fastwork_rewards_claim",
			Description: "Claim mission points. With mission_id it claims one mission; without it every open mission " +
				"is attempted and the per-mission outcome is reported.",
			Schema: obj(map[string]any{"mission_id": str("mission id; omit to claim everything claimable")}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if missionID := argString(args, "mission_id"); missionID != "" {
					data, err := s.rewards.ClaimMission(ctx, missionID)
					if err != nil {
						return nil, err
					}
					return map[string]any{"mission_id": missionID, "claimed": true, "result": decodeBody(data)}, nil
				}
				results, err := s.rewards.ClaimAll(ctx)
				if err != nil {
					return nil, err
				}
				claimed := 0
				for _, result := range results {
					if result.Claimed {
						claimed++
					}
				}
				return map[string]any{"claimed_count": claimed, "results": results}, nil
			},
		},
		{
			Name:        "fastwork_rewards_history",
			Description: "Point transactions. Earnings by default, redemptions with burn=true.",
			Schema: obj(map[string]any{
				"page":  num("page number, default 1"),
				"limit": num("entries per page, default 20"),
				"burn":  flag("show redemptions instead of earnings"),
			}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				page, limit := argInt(args, "page", 1), argInt(args, "limit", 20)
				if argBool(args, "burn") {
					return s.rewards.BurnHistory(ctx, page, limit)
				}
				return s.rewards.EarnHistory(ctx, page, limit)
			},
		},
		{
			Name:        "fastwork_rewards_catalog",
			Description: "Rewards that points can be redeemed for. Set affordable to keep only what the balance covers.",
			Schema:      obj(map[string]any{"affordable": flag("only rewards within the current balance")}),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				catalog, err := s.rewards.Rewards(ctx)
				if err != nil {
					return nil, err
				}
				if !argBool(args, "affordable") {
					return catalog, nil
				}
				points, err := s.rewards.Points(ctx)
				if err != nil {
					return nil, err
				}
				filtered := catalog[:0:0]
				for _, reward := range catalog {
					if reward.Points <= points.Points {
						filtered = append(filtered, reward)
					}
				}
				return map[string]any{"balance": points.Points, "rewards": filtered}, nil
			},
		},
		{
			Name: "fastwork_rewards_redeem",
			Description: "Spend points on a catalog reward. Points are deducted immediately and cannot be refunded, " +
				"so confirm must be true.",
			Schema: obj(map[string]any{
				"reward_id": str("reward id from fastwork_rewards_catalog"),
				"confirm":   flag("must be true to proceed"),
			}, "reward_id", "confirm"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				if !argBool(args, "confirm") {
					return nil, fmt.Errorf("refusing to redeem: set confirm=true only after the user approves spending points")
				}
				rewardID := argString(args, "reward_id")
				data, err := s.rewards.Redeem(ctx, rewardID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"reward_id": rewardID, "redeemed": true, "result": decodeBody(data)}, nil
			},
		},
		{
			Name:        "fastwork_presence_ping",
			Description: "Record the seller online check-in for today (drives the weekly online streak).",
			Schema:      obj(map[string]any{}),
			Handler: func(ctx context.Context, s *Server, _ map[string]any) (any, error) {
				if err := s.client.Presence(ctx, ""); err != nil {
					return nil, err
				}
				return map[string]any{"presence": "sent", "at": time.Now().UTC()}, nil
			},
		},
		{
			Name: "fastwork_api_call",
			Description: "Escape hatch for endpoints without a dedicated tool. base is api (api.fastwork.id), " +
				"seller (seller.fastwork.id), chat (chat-api.fastwork.id/api), or chatbff (chat.fastwork.id/api).",
			Schema: obj(map[string]any{
				"method": str("HTTP method, default POST"),
				"path":   str("path such as /api/v4/product.getMyServices"),
				"base":   str("api, seller, chat, or chatbff (chat.fastwork.id/api); default api"),
				"body":   map[string]any{"type": "object", "description": "JSON request body"},
			}, "path"),
			Handler: func(ctx context.Context, s *Server, args map[string]any) (any, error) {
				method := strings.ToUpper(argString(args, "method"))
				if method == "" {
					method = http.MethodPost
				}
				path := argString(args, "path")
				cfg := s.client.Config()
				base := cfg.APIBase
				switch strings.ToLower(argString(args, "base")) {
				case "", "api":
				case "seller":
					base = cfg.SellerBase
				case "chat":
					base = strings.TrimSuffix(s.chat.Config().APIBase, "/api")
					path = "/api/" + strings.TrimPrefix(path, "/")
				case "chatbff":
					// The chat web app backend authenticates with a cookie, so route
					// it through the BFF client instead of the bearer client.
					var out json.RawMessage
					body, _ := args["body"].(map[string]any)
					if err := s.bff.Call(ctx, strings.TrimPrefix(path, "/"), body, &out); err != nil {
						return map[string]any{"error": err.Error()}, nil
					}
					return map[string]any{"status": 200, "body": decodeBody(out)}, nil
				default:
					return nil, fmt.Errorf("unknown base %q: use api, seller, or chat", argString(args, "base"))
				}

				var body any
				if raw, ok := args["body"]; ok && raw != nil {
					body = raw
				}
				resp, err := s.client.Do(ctx, fastwork.Request{Method: method, URL: path, Base: base, Body: body})
				result := map[string]any{}
				if resp != nil {
					result["status"] = resp.StatusCode
					result["body"] = decodeBody(resp.Body)
				}
				if err != nil {
					result["error"] = err.Error()
				}
				return result, nil
			},
		},
	}
}

func decodeBody(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	var out any
	if err := json.Unmarshal(raw, &out); err == nil {
		return out
	}
	return string(raw)
}

func (s *Server) toolSchemas() []map[string]any {
	list := tools()
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		out = append(out, map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.Schema,
		})
	}
	return out
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, error) {
	var call struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: "invalid tools/call params: " + err.Error()}
		}
	}
	if call.Arguments == nil {
		call.Arguments = map[string]any{}
	}

	for _, t := range tools() {
		if t.Name != call.Name {
			continue
		}
		if !t.SkipSession {
			if err := s.ensureSession(ctx); err != nil {
				return toolError(err), nil
			}
		}
		result, err := t.Handler(ctx, s, call.Arguments)
		if err != nil {
			return toolError(err), nil
		}
		if persistErr := s.client.Persist(); persistErr != nil {
			s.logf("persist session: %v", persistErr)
		}
		return toolResult(result)
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "unknown tool " + call.Name}
}

func toolResult(result any) (any, error) {
	text, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(text)}},
	}, nil
}

func toolError(err error) any {
	return map[string]any{
		"isError": true,
		"content": []map[string]any{{"type": "text", "text": err.Error()}},
	}
}

func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func argInt(args map[string]any, key string, fallback int) int {
	switch v := args[key].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
	case string:
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return fallback
}

func argBool(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	}
	return false
}

func argStrings(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		if single := argString(args, key); single != "" {
			return strings.Split(single, ",")
		}
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

// readToolFile resolves a file argument given as file_path or content_base64.
func readToolFile(args map[string]any) ([]byte, string, error) {
	fileName := argString(args, "file_name")
	switch {
	case argString(args, "file_path") != "":
		path := argString(args, "file_path")
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("read %s: %w", path, err)
		}
		if fileName == "" {
			fileName = filepath.Base(path)
		}
		return data, fileName, nil
	case argString(args, "content_base64") != "":
		data, err := base64.StdEncoding.DecodeString(argString(args, "content_base64"))
		if err != nil {
			return nil, "", fmt.Errorf("decode content_base64: %w", err)
		}
		if fileName == "" {
			return nil, "", fmt.Errorf("file_name is required with content_base64")
		}
		return data, fileName, nil
	default:
		return nil, "", fmt.Errorf("provide file_path or content_base64")
	}
}
