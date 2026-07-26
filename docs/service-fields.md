# Service (product) fields

Everything writable through `POST api.fastwork.id/v1/products.update`. The call takes a partial patch: send `product_id` plus only the fields you change, and it answers `{"success": true}`. Read the section back to confirm what was stored.

Field names, grouping, and limits come from the seller product form (`basic-info`, `searchable-info`, `packages`, `album` steps) and were verified against a live draft.

`fastworks service schema` and the MCP tool `fastwork_service_schema` return this same table at runtime.

## basic-info

| Field | Type | Required to submit | Rules |
| --- | --- | --- | --- |
| `product_id` | string (uuid) | yes | always required |
| `title` | string | yes | ≤ 100 chars, no contact info |
| `description` | string | yes | 50–5000 chars, no contact info |
| `base_price` | number | yes | IDR, ≥ the subcategory `minimum_price` |
| `category_id` | string (uuid) | yes | must match the subcategory's parent |
| `subcategory_id` | string (uuid) | yes | drives minimum price and review rules |
| `cover_image` | `{url, thumbnail_url, caption}` | yes | from `upload/v2/product`; `{}` clears it |
| `socials` | `[{platform, name, url}]` | no | only for subcategories whose metadata allows socials; `url` must be http(s), values ≤ 100 chars |
| `support_online` | boolean | no | online delivery, default `true` on new drafts |
| `support_at_pin` | boolean | no | on-site at buyer location, needs `region_ids` |
| `support_at_store` | boolean | no | at seller location, needs `store_location` |
| `region_ids` | `[string]` | no | coverage regions for `support_at_pin` |
| `store_location` | object | no | `{place_id, note, …}` from the maps endpoints |

## searchable-info

| Field | Type | Rules |
| --- | --- | --- |
| `tags` | `[string]` | ≤ 30 tags, each ≤ 50 chars, no contact info |

## packages

| Field | Type | Rules |
| --- | --- | --- |
| `package_type` | `"list"` or `"table"` | `table` shows the comparison grid and uses `package_deliverable_list` |
| `packages` | array of package objects | at least one active package is required to submit |
| `package_deliverable_list` | `[string]` | row labels for the comparison grid, `table` only |

Package object:

```json
{
  "id": "",
  "name": "Paket Basic",
  "description": "Chatbot AI 1 kanal dengan alur FAQ hingga 20 pertanyaan.",
  "price": 500000,
  "deliverables": ["Chatbot 1 kanal", "Deploy ke akun Anda"],
  "delivery_times": 5,
  "revision_times": 2,
  "is_revision_times_unlimited": false,
  "active": true
}
```

`id` is empty for new packages, `delivery_times` is in days, and `revision_times` is ignored when `is_revision_times_unlimited` is true.

## album

| Field | Type | Rules |
| --- | --- | --- |
| `images` | `[{url, thumbnail_url, caption}]` | ≤ 30 images, caption ≤ 100 chars, each file ≤ 10 MB and ≤ 6000 px per side |
| `videos` | `[{url}]` | YouTube URL; the form handles a single video |

Upload first, then patch:

```bash
fastworks service upload --id PRODUCT_ID --file cover.png     # returns url + thumbnail_url
fastworks service update --id PRODUCT_ID --data '{"images":[{"url":"…","thumbnail_url":"…","caption":null}]}'
```

## Other service endpoints

| Action | Call |
| --- | --- |
| auto reply | `POST /v1/products.updateAutoMessage` `{product_id, auto_message, enable_auto_message}` — message ≤ 4000 chars |
| submit for review | `POST /v1/products.submit` `{product_id}` |
| search visibility | `PUT /api/v4/products/{id}/show` `{show}` (approved services only) |
| delete | `PUT /api/product/{id}/remove` `{}` — permanent |

## Read sections

| Section | Call |
| --- | --- |
| `basic` | `POST /v1/products.getBasic` |
| `packages` | `POST /v1/products.getPackages` |
| `media` | `POST /v1/products.getMedia` |
| `metadata` | `POST /v1/products.getMetadata` (holds `tags`) |
| `detail` | `POST /v1/products.getDetail` (draft plus live snapshot) |

## Create-to-submit order

1. `POST /v1/products.create` `{}` → `product_id` (draft, holds one product slot)
2. `POST /v1/categories.listWithSubcategories` → pick `category_id`, `subcategory_id`, read `minimum_price`
3. `POST /upload/v2/product?file_name=…&product_id=…` with raw file bytes for each image
4. `products.update` with the basic-info fields
5. `products.update` with `images` (and `videos`)
6. `products.update` with `package_type`, `packages`, `package_deliverable_list`
7. `products.update` with `tags`
8. `POST /v1/products.submit` `{product_id}` → status becomes pending review

Fastwork rejects contact information anywhere in title, description, tags, captions, or social fields, and rejects `base_price` below the subcategory minimum.
