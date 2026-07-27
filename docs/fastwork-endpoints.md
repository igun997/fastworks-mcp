# Observed Fastwork endpoints

Captured from the seller web app (`seller.fastwork.id`), the chat app (`chat.fastwork.id`), and their backends. No official API exists; treat everything here as subject to change.

Hosts:

| Host | Role |
| --- | --- |
| `api.fastwork.id` | main API: auth, orders, products, GraphQL, notifications, uploads |
| `seller.fastwork.id` | seller UI plus a thin BFF (`/api/user`, `/callback`) |
| `chat-api.fastwork.id` | chat REST (`/api/*`) and Phoenix socket (`/socket/websocket`) |
| `chat.fastwork.id` | chat UI plus its own BFF (`/api/*`) |

Auth: `Authorization: Bearer <accessToken>` on `api.fastwork.id` and `chat-api.fastwork.id`. The seller BFF reads the `accessToken` cookie (domain `.fastwork.id`). Requests also carry `fw-locale: id-ID` and a browser-like user agent.

## Auth

| Method | Path | Body | Notes |
| --- | --- | --- | --- |
| POST | `api /auth/v2/login` | `{callback_url, client_id, auth_user, password}` | returns `data.authorization_code`, expires in ~1h, single use |
| GET | `seller /callback?redirect=…&code=…` | – | 307 with `Set-Cookie: accessToken=<JWT>` (`exp` ≈ 1 year) |
| POST | `seller /api/user` | `{accessToken}` | returns `{user, isLoggedIn, accessToken}` |
| POST | `seller /logout` | – | clears cookies |

JWT payload: `user_id`, `role`, `iss: fastwork`, `sub`, `exp`.

## Orders and notifications

| Method | Path | Body |
| --- | --- | --- |
| POST | `api /api/v4/user/{userId}/my-orders` | `{page, page_size, status}` — status 2 = selling, 4 = waiting for approval |
| POST | `api /v3/fastwork.NotificationService/GetNotification` | `{}` |
| POST | `api /v3/fastwork.NotificationService/SetSeenNotification` | `{}` |

Notification entries carry `resourceType` (`order`), `resourceCode`, `event`, `header`, `body`.

## Services (products)

| Method | Path | Body |
| --- | --- | --- |
| POST | `api /v1/products.create` | `{}` → `{product_id}` |
| POST | `api /v1/products.update` | partial patch plus `product_id` |
| POST | `api /v1/products.submit` | `{product_id}` |
| POST | `api /v1/products.getBasic` | `{product_id}` |
| POST | `api /v1/products.getPackages` | `{product_id}` |
| POST | `api /v1/products.getMedia` | `{product_id}` |
| POST | `api /v1/products.getMetadata` | `{product_id}` |
| POST | `api /v1/products.getDetail` | `{product_id}` |
| POST | `api /v1/products.listByUser` | `{with_live}` |
| POST | `api /v1/products.updateAutoMessage` | `{product_id, auto_message, enable_auto_message}` |
| POST | `api /v1/categories.listWithSubcategories` | `{}` |
| PUT | `api /api/v4/products/{id}/show` | `{show}` |
| PUT | `api /api/product/{id}/remove` | `{}` — permanent |
| POST | `api /upload/v2/product?file_name=…&product_id=…` | raw bytes, `Content-Type` of the file → `{url, thumbnail_url}` |
| POST | `api /api/v4/product.getMyServices` | `{}` |
| POST | `api /api/v4/product.getStats` | `{product_id}` |
| POST | `api /api/v4/product.getMonthlyStats` | `{product_id}` |
| POST | `api /api/v1/subcategory.suggestForProduct` | subcategory suggestions |

Basic section fields: `title`, `description`, `base_price`, `category_id`, `subcategory_id`, `cover_image`, `package_type`, `support_online`, `support_at_pin`, `support_at_store`, `region_ids`, `store_location`, `metadata`.

Package fields: `name`, `price`, `active`, `description`, `deliverables`, `delivery_times`, `revision_times`, `is_revision_times_unlimited`.

## Money and stats

| Method | Path | Body |
| --- | --- | --- |
| POST | `api /graphql` | `query { withdrawals(month, year) { … } }` |
| POST | `api /graphql` | `query { user { credits, pending_withdrawal_credits, bank_accounts { … }, withdrawal_tax_summary { … } } }` |
| POST | `api /graphql` | `query { sellerMonthlyIncome { data { completed_orders, date, seller_earn_amounts } } }` |
| POST | `api /graphql` | `query { sellerProductMonthlyStats { total { … } data { … } } }` |
| POST | `api /graphql` | `mutation-ish query { yearlyTaxReceipts(year) { success } }` |
| POST | `api /api/v4/withdrawal.getDetails` | `{id}` |
| POST | `api /api/v4/user.getCommissionTierDetail` | `{}` |
| POST | `api /user/v2/seller.getBehaviorStats` | `{}` → rating, response time, weekly check-ins |
| POST | `api /user/v2/seller.getPersonalInfo` | `{}` |
| POST | `api /user/v2/seller.getBankAccount` | `{}` |
| PUT | `api /api/v4/user/{userId}/online-stats` | empty body — daily online check-in |

## Chat

REST on `chat-api.fastwork.id`:

| Method | Path | Body |
| --- | --- | --- |
| POST | `/api/rooms.list` | `{limit, room_ts, filters}` |
| POST | `/api/rooms.get` | `{room_id}` or `{reference_code}` / `{order_code}` / `{order_id}` |
| POST | `/api/rooms.listMessages` | `{room_id, prev_limit, next_limit, message_id?}` |
| POST | `/api/rooms.markAsRead` | `{room_id}` |
| POST | `/api/messages.unsend` | `{message_id}` |
| POST | `/api/users.getUnreadMessagesCount` | `{}` |

Realtime (Phoenix v2, JSON frames `[join_ref, ref, topic, event, payload]`):

- endpoint `wss://chat-api.fastwork.id/socket/websocket?vsn=2.0.0&token=<accessToken>`
- join topic `user:<userId>`, reuse the join ref for later pushes
- heartbeat `[null, ref, "phoenix", "heartbeat", {}]` every 10s
- push `send_message` with `{room_id, message, message_type, data, parent_message_id}`
- server events: `new_message_received`, `message_updated`, `room_updated`, `read_receive_updated`, `unread_messages_count_updated`, `order_updated`

Chat web app backend on `chat.fastwork.id/api` (cookie auth plus a same-origin `Origin` header):

| Method | Path | Body |
| --- | --- | --- |
| POST | `upload/upload.chatImage?room_id=…&file_name=…` | raw bytes → `{image_object_key, thumbnail_object_key, …}` |
| POST | `upload/upload.chatFile?room_id=…&file_name=…` | raw bytes → `{id, file_object_key, file_url}` |
| POST | `v1/orders.getForChat` | `{order_id}` or `{order_code}` |
| POST | `v1/orders.listForChat` | `{counterparty_user_id}` |
| POST | `v1/orders.list` | filters |
| POST | `v1/orders.createInquiry` | `{product_id, counterparty_user_id, source}` |
| POST | `v1/orders.submitWork` | `{order_code, files[]}` |
| POST | `v1/orders.listSubmitWorks` | `{order_id}` |
| POST | `order/order.createQuotation` | `{order_id, payload}` |
| POST | `order/order.cancelQuotation` | `{order_id}` |
| POST | `order/order.getMilestoneQuotations` | `{master_order_id}` |
| POST | `order/order.getMilestoneDetail` | `{order_id}` |
| POST | `v1/quotationTemplates.list|create|update|delete` | template payloads |
| POST | `review/review.submitSellerReviewBuyer` | `{order_id, payload{rating, description, nps_score}}` |
| POST | `linkshell/rooms.listMedia` / `rooms.listFile` | `{room_id, limit}` |
| POST | `linkshell/search.query` | `{room_id, query, limit}` |
| POST | `user/user.me`, `user/user.online`, `notifications/notifications.get`, `pre-message/preMessage.*`, `linkshell/stickers.*` | `{}` or small payloads |

Buyer-side operations exist on the same host (`v1/orders.approve`, `order/order.rejectWork`, `order/order.acceptQuotation`) but a seller session cannot use them. Payload details: [chat-and-orders.md](chat-and-orders.md).

## Jobboard and rewards

Separate hosts with their own auth. Full reference: [jobboard-and-rewards.md](jobboard-and-rewards.md).

| Host | Auth | Key paths |
| --- | --- | --- |
| `jobboard-api.fastwork.id/api` | bearer + jobboard `Origin` | `jobs`, `jobs/{id}`, `jobs/{id}/offers` (GET and POST), `me`, `me/job-freelance-offers`, `me/jobs`, `tags`, `job-freelance-offers/{id}` (DELETE) |
| `api.fastwork.id` | bearer | `upload/v2/jobboard/brief?file_name=…&job_id=…` (raw bytes) |
| `rewards.fastwork.id/api` | cookie + rewards `Origin` | `points.getByUser`, `points.enroll`, `points.listEarnHistory`, `points.listBurnHistory`, `missions.list`, `missions.challenge`, `rewards.list`, `rewards.redeem`, `user.online` |

## Error shapes

```json
{"error":{"error_code":"unauthorized","status":401,"message":"Unauthorized"}}
{"errors":{"code":"ROOM_NOT_FOUND","detail":"ROOM_NOT_FOUND"}}
{"errors":[{"message":"..."}],"data":null}
```

```json
{"ok":false,"error":{"code":"MISSIONS_CONDITION_NOT_MET","detail":"…"}}
```

A 401 from `api.fastwork.id` means the token was rejected; re-run the login chain. Rewards returns HTTP 200 with `ok: false` for business errors, and the jobboard returns `{"errors":{"detail":…}}`.
