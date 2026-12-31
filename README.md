# Threads Ireland News Bot (Go + Firestore + Cloud Run Job)

A Go-based Google Cloud Run Job that reads collected Japanese Ireland news editions from Cloud Firestore (`editions/{editionId}`) and publishes each item as an independent top-level Threads post with its verified article link attached via the official Meta Threads Graph API.

Built with **zero external dependencies** (Go standard library only), making it fast and reliable to build and deploy directly to Cloud Run.

## Project Structure

```text
.
├── cmd/job/main.go             # Cloud Run Job entrypoint
├── internal/
│   ├── config/                 # Environment variable configuration & validation
│   ├── firestore/              # Cloud Firestore REST API v1 reader & edition ID helpers
│   ├── job/                    # End-to-end job orchestration, deduplication & retry logic
│   ├── post/                   # Post formatting, Threads character counting & URL checks
│   └── threads/                # Meta Threads Graph API client (containers, status, recent posts)
├── cloudbuild.yaml             # Cloud Build CI/CD pipeline for Cloud Run Job
├── Dockerfile                  # Multi-stage build (golang:1.23-alpine -> distroless)
├── go.mod
├── .env.example
└── .gitignore
```

## How It Works

1. **Edition selection**: Computes `YYYY-MM-DD-am` (before 12:00), `YYYY-MM-DD-noon` (12:00–17:59), or `YYYY-MM-DD-pm` (18:00+) in `TIMEZONE` (`Europe/Dublin` by default), unless overridden by `EDITION_ID`.
2. **Firestore read & filtering**: Reads `editions/{editionId}` (never falling back to older editions), drops expired items (`validUntil <= now`) and items missing a headline or lead, and keeps up to `NEWS_COUNT` (default `5`, max `8`) items in priority order.
3. **Deduplication**: Reads the account's recent Threads posts (`GET /v1.0/{user_id}/threads?fields=id,text,timestamp&limit=50`) and skips items whose `【headline】` was already posted in the current edition's slot (`00:00`, `12:00`, or `18:00` in `TIMEZONE`).
4. **Publishing**: For each remaining item, formats `【headline】\nlead\n\ndetail` (dropping `detail` if over Threads' 500-character limit), creates a `TEXT` container with `topic_tag` and `link_attachment` (falling back to an inline URL, then no link if Threads rejects the link with a non-auth 400), polls container status until `FINISHED`, and calls `threads_publish`.

## Environment Variables

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `GCP_PROJECT_ID` | Yes | — | GCP project ID hosting Firestore |
| `FIRESTORE_DATABASE_ID` | No | `ireland-news` | Firestore database ID |
| `TIMEZONE` | No | `Europe/Dublin` | IANA timezone for edition slot calculation |
| `EDITION_ID` | No | *(auto)* | Manual edition ID override (e.g. `2026-12-24-am`) |
| `NEWS_COUNT` | No | `5` | Max posts per run (`1`–`8`) |
| `THREADS_USER_ID` | Unless `DRY_RUN=true` | — | Meta Threads user ID |
| `THREADS_ACCESS_TOKEN` | Unless `DRY_RUN=true` | — | Long-lived Meta Threads access token |
| `THREADS_TOPIC_TAG` | No | `アイルランド生活` | `topic_tag` attached to every post |
| `DRY_RUN` | No | `false` | Read Firestore and print formatted posts without calling Threads |
| `FIRESTORE_ACCESS_TOKEN` | No | — | Optional local bearer token override for Firestore (otherwise ADC or GCE metadata is used) |

## Meta Threads API Setup

To publish text posts via the official Threads API, you need **`THREADS_USER_ID`** and a long-lived **`THREADS_ACCESS_TOKEN`** with:
- `threads_basic` (used to read recent posts for deduplication)
- `threads_content_publish` (used to create containers and publish posts)

### Token Refresh (Every 60 Days)
Long-lived tokens expire after 60 days. Once a token is at least 24 hours old (and before it expires), refresh it via:
```bash
curl -G "https://graph.threads.net/refresh_access_token" \
  -d "grant_type=th_refresh_token" \
  -d "access_token=<THREADS_ACCESS_TOKEN>"
```

## Schedule

Cloud Scheduler triggers the Cloud Run Job 3 times daily in `Europe/Dublin` (`0 8,14,20 * * *`), one hour after `ireland-news-collector` runs (`07:00`, `13:00`, `19:00`).

## Local Development & Testing

```bash
gofmt -l .
go vet ./...
go test -race -cover ./...
```

Run a local dry run against Firestore (no Threads credentials required):
```bash
GCP_PROJECT_ID=renbaitter DRY_RUN=true go run ./cmd/job
```
