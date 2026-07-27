# Chat attachments, work submission, and proposals

Two different backends serve chat:

| Host | Auth | Used for |
| --- | --- | --- |
| `chat-api.fastwork.id/api` | `Authorization: Bearer <accessToken>` | rooms, message history, mark read, unsend, unread count |
| `chat.fastwork.id/api` (the web app BFF) | `accessToken` cookie **and** a same-origin `Origin` header | uploads, orders in chat, quotations, reviews, shared media |
| `wss://chat-api.fastwork.id/socket/websocket` | `token` query parameter | realtime events and sending messages |

The BFF rejects form-like POSTs without `Origin: https://chat.fastwork.id` (SvelteKit CSRF protection), and it ignores bearer tokens — it answers `No token provided` unless the cookie is present. Both are handled by `internal/chat.BFF`.

## Attachments

Uploading and sending are two steps. Uploading alone posts nothing to the room.

1. `POST chat.fastwork.id/api/upload/upload.chatImage?room_id=…&file_name=…` — raw file bytes, `Content-Type` of the file
   → `{data: {image_url, image_object_key, thumbnail_url, thumbnail_object_key}}`
2. socket push `send_message`:

```json
{
  "room_id": "…",
  "message": "IMAGE",
  "message_type": "image",
  "data": { "file_name": "cover.png", "url": "<image_object_key>", "thumbnailUrl": "<thumbnail_object_key>", "gallery_id": "<uuid>" }
}
```

Files use `upload/upload.chatFile` → `{data: {id, file_url, file_object_key}}` and:

```json
{
  "room_id": "…",
  "message": "FILE",
  "message_type": "file",
  "data": { "file_name": "report.pdf", "file_type": "application/pdf", "size": 20481, "url": "<file_object_key>" }
}
```

`gallery_id` groups images sent in one batch. The stored `*_object_key` values are what messages carry; the signed `*_url` values are short-lived previews.

CLI:

```bash
fastworks chat send --room ROOM_ID --image progress.png --message "Update hari ini"
fastworks chat send --room ROOM_ID --file build.zip
fastworks chat media --room ROOM_ID            # images shared in the room
fastworks chat media --room ROOM_ID --files    # files shared in the room
```

MCP: `fastwork_chat_send_image`, `fastwork_chat_send_file` (both accept `file_path` or `content_base64`, plus an optional `caption`), `fastwork_chat_media_list`.

Message types the app uses: `text`, `image`, `file`, `voice`, `sticker`, `system`, `unsent`, `quotation`, `new_quotation`, `invoice`, `receipt`, `order_approved`, `order_working`, `meeting_room`, `deliverables`, `fasthire_order`.

## Sending progress and deliverables

`POST chat.fastwork.id/api/v1/orders.submitWork`

```json
{
  "order_code": "SOD105EI",
  "files": [
    { "url": "https://drive.example/progress-week-1" },
    { "file_name": "build.zip", "file_type": "application/zip", "size": 20481, "url": "<file_object_key>" }
  ]
}
```

Links need only `url`. Uploaded files reuse `upload/upload.chatFile`, so a room id is required to store them. The buyer then approves with `v1/orders.approve` or rejects with `order/order.rejectWork`; both are buyer-side and cannot be called from a seller session. Submitting against a closed order answers `INVALID_ORDER_STATUS`.

```bash
fastworks order works --order ORDER_ID                     # what was already delivered
fastworks order submit-work --code SOD105EI --link https://drive.example/progress
fastworks order submit-work --code SOD105EI --room ROOM_ID --file build.zip --file notes.pdf
```

MCP: `fastwork_order_works`, `fastwork_order_submit_work`.

## Proposals (quotations)

`POST chat.fastwork.id/api/order/order.createQuotation`

```json
{
  "order_id": "…",
  "payload": {
    "hiring_type": "individual",
    "type": "SINGLE",
    "wht_deducted": false,
    "quotations": [
      {
        "name": null,
        "description": "Chatbot AI 1 kanal dengan alur FAQ",
        "deliverables": "Chatbot aktif, dokumentasi, sesi serah terima",
        "delivery_time": 7,
        "editable_time": 2,
        "editables": "Alur percakapan dan salinan teks",
        "starting_date": "2026-08-01",
        "end_date": "2026-08-07",
        "price": 500000,
        "remark": ""
      }
    ]
  }
}
```

| Field | Notes |
| --- | --- |
| `hiring_type` | `individual`, `company`, or `company_in_wht` (Thai withholding tax) |
| `type` | `SINGLE` for one quotation, `MILESTONE` for staged work (one line per stage) |
| `wht_deducted` | true only with `company_in_wht` |
| `delivery_time` | working days; the web app computes `end_date - starting_date + 1` |
| `editable_time` / `editables` | revision count and what may be revised; `editables` stays empty when the count is 0 |
| `name` | stage name for milestones, `null` for a single quotation |

No existing order yet? Open one first: `POST v1/orders.createInquiry {product_id, counterparty_user_id, source}` returns the order id the quotation attaches to.

```bash
fastworks order quotation show   --order ORDER_ID
fastworks order quotation create --order ORDER_ID --file quotation.json
fastworks order quotation create --product PRODUCT_ID --buyer BUYER_USER_ID --file quotation.json
fastworks order quotation cancel --order ORDER_ID
fastworks order templates                      # saved quotation templates
fastworks order milestones --master ORDER_ID   # staged proposals
```

MCP: `fastwork_quotation_schema` (read this first), `fastwork_quotation_create`, `fastwork_quotation_cancel`, `fastwork_quotation_templates`, `fastwork_order_milestones`.

Accepting a quotation and paying is buyer-side (`order/order.acceptQuotation` with a redirect URL), so a seller session can only send, replace, or withdraw a proposal.

## Reviewing the client

`POST chat.fastwork.id/api/review/review.submitSellerReviewBuyer`

```json
{
  "order_id": "…",
  "payload": { "rating": 5, "description": "Brief jelas, komunikasi cepat", "nps_score": { "score": 9, "description": "" } }
}
```

```bash
fastworks order review --order ORDER_ID --rating 5 --comment "Brief jelas, komunikasi cepat" --nps 9
```

MCP: `fastwork_order_review_buyer`.

## Other BFF operations

Reachable through `fastworks api` is bearer-only, so use the `chatbff` base in the MCP escape hatch (`fastwork_api_call` with `base: "chatbff"`) or `chat.BFF.Call` in Go:

`v1/orders.list`, `v1/orders.listForChat`, `order/order.getSummary`, `order/order.getInvoiceDetail`, `order/order.getMilestoneDetail`, `order/order.continueNextMilestone`, `order/order.terminateMilestone`, `v1/quotationTemplates.create|update|delete`, `v1/disputes.create|respond|cancel`, `dispute/dispute.uploadEvidence`, `pre-message/preMessage.*`, `linkshell/search.query`, `notifications/notifications.get|seen`, `rewards/points.getByUser`, `v4/violationReport.create`.
