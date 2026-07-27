# Jobboard bidding and Fastwork Rewards

Two more hosts, two more auth styles:

| Host | Auth | Used for |
| --- | --- | --- |
| `jobboard-api.fastwork.id/api` | `Authorization: Bearer <accessToken>` plus `Origin: https://jobboard.fastwork.id` | browsing jobs, bidding, bid quota |
| `api.fastwork.id/upload/v2/jobboard/brief` | bearer | bid attachments |
| `rewards.fastwork.id/api` | `accessToken` cookie plus `Origin: https://rewards.fastwork.id` | points, missions, claims, redemption catalog |

## Jobboard

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/api/jobs` | `page`, `page_size`, `order_by[]=inserted_at`, `order_directions[]=desc`, `filters[N][field]` / `filters[N][value]` |
| GET | `/api/jobs/{id}` | full brief |
| GET | `/api/jobs/{id}/offers` | bids already placed, useful for pricing |
| GET | `/api/me` | bid and job-post quota |
| GET | `/api/me/job-freelance-offers` | your bids, paginated |
| GET | `/api/me/jobs` | jobs you posted |
| GET | `/api/tags` | categories with ids |
| POST | `/api/jobs/{id}/offers` | place a bid |
| DELETE | `/api/job-freelance-offers/{offer_id}` | withdraw a bid |
| POST | `api.fastwork.id/upload/v2/jobboard/brief?file_name=…&job_id=…` | raw bytes → `{data:{id, url}}` |

Known filter fields are `kind` (`standard` or `enterprise`) and `tag_id`. There is no text-search filter — unknown fields answer `400 Invalid filter parameters` — so `--search` matches title and description locally while paging.

Bid payload:

```json
{
  "job_freelance_offer": {
    "product_id": "<your service id>",
    "description": "pitch, 100 to 2000 characters",
    "budget": 4000000,
    "working_days": 21,
    "brief_url": "https://www.example.com",
    "brief_files": [{ "id": "…", "url": "https://…" }]
  }
}
```

| Field | Rule |
| --- | --- |
| `description` | 100–2000 characters, no contact info |
| `budget` | your price in IDR, at least 1 (independent of the buyer's stated budget) |
| `working_days` | delivery time in days, at least 1 |
| `brief_url` / `brief_files` | at least one of the two is required |
| `product_id` | links one of your services to the bid |

```bash
fastworks jobboard quota                                  # bids used / allowed
fastworks jobboard tags
fastworks jobboard jobs --tag TAG_ID --limit 10 --open     # --open hides jobs already bid on
fastworks jobboard jobs --search "website" --limit 5
fastworks jobboard job --id JOB_ID
fastworks jobboard offers --id JOB_ID                      # competing bids
fastworks jobboard bid --job JOB_ID --product SERVICE_ID \
  --description-file pitch.txt --budget 4000000 --days 21 \
  --brief-url https://www.example.com [--file portfolio.pdf] [--dry-run]
fastworks jobboard my-bids
fastworks jobboard withdraw --offer BID_ID --yes
fastworks jobboard schema                                  # payload reference
```

MCP: `fastwork_jobboard_jobs`, `fastwork_jobboard_job`, `fastwork_jobboard_job_offers`, `fastwork_jobboard_quota`, `fastwork_jobboard_tags`, `fastwork_jobboard_bid_schema`, `fastwork_jobboard_bid` (supports `dry_run` and `files` with `file_path` or `content_base64`), `fastwork_jobboard_my_bids`, `fastwork_jobboard_bid_withdraw` (needs `confirm: true`).

Notes:

- Bids are quota-limited (`max_freelance_offers_count`, 10 on a standard seller account).
- A job accepts one bid per seller; `already_offered` flips to true afterwards.
- A placed bid shows `status: approved` once it reaches the job owner.

## Rewards

All operations are POST to `rewards.fastwork.id/api/<op>` with a JSON body. The backend answers HTTP 200 with `{"ok": false, "error": {...}}` for business errors, so treat `ok` as the real status.

| Operation | Body | Notes |
| --- | --- | --- |
| `points.getByUser` | `{}` | balance, cash value, expiring points |
| `points.enroll` | `{}` | joins the program |
| `missions.list` | `{}` | missions with `user_challenge_completed` |
| `missions.challenge` | `{mission_id}` | claim points |
| `points.listEarnHistory` | `{page, page_size}` | earnings |
| `points.listBurnHistory` | `{page, page_size}` | redemptions |
| `rewards.list` | `{}` | redemption catalog |
| `rewards.redeem` | `{reward_id}` | spends points |
| `user.online` | `{userId}` | activity ping |

Common error codes: `MISSIONS_ALREADY_COMPLETED_BY_USER`, `MISSIONS_CONDITION_NOT_MET`, `SCHEMA_VALIDATION_FAILED` (with a per-field detail map).

```bash
fastworks rewards points
fastworks rewards missions --open        # only what is still claimable
fastworks rewards claim                  # tries every open mission, reports each outcome
fastworks rewards claim --mission MISSION_ID
fastworks rewards history [--burn] [--limit 20]
fastworks rewards catalog [--affordable]
fastworks rewards redeem --reward REWARD_ID --yes
```

MCP: `fastwork_rewards_points`, `fastwork_rewards_missions`, `fastwork_rewards_claim` (omit `mission_id` to claim everything claimable), `fastwork_rewards_history`, `fastwork_rewards_catalog`, `fastwork_rewards_redeem` (needs `confirm: true`).

Mission types seen on a seller account: `daily_checkin` (1 point, resets daily), `has_payment`, `has_approved_order`, `has_repeated_order`, `has_first_approved_job` (5 points each, one-off). Claiming a mission whose criteria are unmet returns `MISSIONS_CONDITION_NOT_MET` and changes nothing, which is why `claim` without a mission id is safe to run on a schedule.
