# 0xespace-core

Go backend for [0xespace.com](https://0xespace.com). It replaces the Python `0xe-space-backend` and the `0xespace-backbone` mail service. It runs against the **same PostgreSQL database**, so existing users, passwords and posts keep working.

Stack: Go · gin · GORM (pgx) · goose · slog · go-mail · Docker (alpine)

## Quick start (Docker)

PostgreSQL is a **standalone** compose project (`deploy/postgres`), so stopping or redeploying the API never touches the database. It owns the shared `0xespace` Docker network, and the API stack joins it.

```sh
# 1. Database (once; it keeps running independently)
cp deploy/postgres/.env.example deploy/postgres/.env
make db-up

# 2. API stack: migrations + API + Mailpit
cp .env.example .env          # DB_USER/DB_PASSWORD/DB_NAME must match deploy/postgres/.env
make up
curl localhost:8080/readyz
```

| Service  | URL                    | Started by   | Notes                                       |
|----------|------------------------|--------------|---------------------------------------------|
| postgres | 127.0.0.1:5432         | `make db-up` | Postgres 17, data in the `0xespace-pgdata` volume |
| api      | http://localhost:8080  | `make up`    | `/healthz` (liveness), `/readyz` (DB check) |
| mailpit  | http://localhost:8025  | `make up`    | catches every email sent in development     |

The one-shot `migrate` service runs `api migrate up` before `api` starts. If Postgres isn't up, `make up` fails with `network 0xespace declared as external, but could not be found`.

To use a Postgres that isn't on the `0xespace` network (e.g. a managed DB), set `COMPOSE_DB_HOST` and `DB_PORT` in `.env`. The `0xespace` network must still exist (`docker network create 0xespace`).

## Local development (without Docker for the API)

```sh
make db-up
docker compose up -d mailpit
make migrate-up
make run
```

## Commands

The binary is a [cobra](https://github.com/spf13/cobra) CLI (`api --help`). Commands live in `internal/cli`, one file per command group:

```sh
api [serve]                          # HTTP server (default)
api migrate up|down|status|version   # goose migrations, embedded in the binary
api migrate up-to|down-to VERSION
api migrate create NAME [--dir migrations]   # needs no env vars
api mail test TO                     # sends the verification template through the configured mailer
api --version
```

To add a command, create `internal/cli/<name>.go` with a `new<Name>Cmd(a *app)` constructor and register it in `NewRootCmd`. Call `a.config()` only if the command needs settings.

`make help` lists the Make targets (`test`, `lint`, `build`, `db-up`, `migrate-new name=...`, …).

## API (v1)

All endpoints take and return JSON. Authenticated endpoints need `Authorization: Bearer <token>`.

| Method | Path | Auth | Body | Success |
|--------|------|------|------|---------|
| POST | `/api/v1/auth/register` | – | `username`, `email`, `password`, `name?` | `201` `{user, verification_email_sent}` |
| POST | `/api/v1/auth/verify-email` | – | `login` (username or email), `code` | `200` session |
| POST | `/api/v1/auth/resend-code` | – | `email` | `202` (always) |
| POST | `/api/v1/auth/login` | – | `login` (username or email), `password` | `200` session |
| POST | `/api/v1/auth/logout` | ✓ | – | `204` (revokes this token only) |
| POST | `/api/v1/auth/password/forgot` | – | `email` | `202` (always) |
| POST | `/api/v1/auth/password/reset` | – | `email`, `code`, `password` | `204` (logs out all devices) |
| GET  | `/api/v1/users/me` | ✓ | – | `200` user |
| GET  | `/api/v1/posts?page=&page_size=` | – | – | `200` page of post summaries (most recently updated first, 200-char `excerpt`) |
| GET  | `/api/v1/posts/:id` | optional | – | `200` post with `rating_avg`, `rating_count`, `my_rating` |
| POST | `/api/v1/posts` | admin | `title`, `content` | `201` post |
| PATCH | `/api/v1/posts/:id` | admin | `title?`, `content?` | `200` post |
| DELETE | `/api/v1/posts/:id` | admin | – | `204` (also deletes its comments and all their ratings) |
| PUT | `/api/v1/posts/:id/rating` | ✓ | `value` (1–5) | `200` rating stats |
| DELETE | `/api/v1/posts/:id/rating` | ✓ | – | `200` rating stats |
| GET  | `/api/v1/posts/:id/comments?page=&page_size=` | optional | – | `200` page of comments (oldest first) |
| POST | `/api/v1/posts/:id/comments` | ✓ | `content` (≤ 5000 chars) | `201` comment |
| PATCH | `/api/v1/comments/:id` | author | `content` | `200` comment |
| DELETE | `/api/v1/comments/:id` | author or admin | – | `204` |
| PUT / DELETE | `/api/v1/comments/:id/rating` | ✓ | `value` (1–5) | `200` rating stats |
| GET  | `/api/v1/kv/:key` | public keys: – / private: admin | – | `200` `{key, value, public, updated_at}` |
| PUT  | `/api/v1/kv/:key` | admin | `value`, `public?` | `200` entry (upsert; omitting `public` keeps it) |
| GET  | `/api/v1/kv` | admin | – | `200` `{items}` |
| GET  | `/api/v1/lobbies?page=&page_size=&mine=` | optional | – | `200` page of lobbies: open public ones plus yours (`mine=true`: only yours), most recently active first, with `role` and `unread` |
| POST | `/api/v1/lobbies` | ✓ | `name`, `is_private?` | `201` lobby (you own it and are its first member) |
| GET  | `/api/v1/lobbies/unread` | ✓ | – | `200` `{items: [{name, unread}], total}` |
| GET  | `/api/v1/lobbies/events` | ✓ | – | SSE stream of your notifications: `message`, `invited`, `closed` |
| GET  | `/api/v1/lobbies/:name` | optional | – | `200` lobby |
| POST | `/api/v1/lobbies/:name/join` | ✓ | – | `200` lobby (public, open lobbies only) |
| POST | `/api/v1/lobbies/:name/leave` | member | – | `204` (not the owner) |
| POST | `/api/v1/lobbies/:name/invites` | owner or admin | `username` | `200` (private, open lobbies only) |
| POST | `/api/v1/lobbies/:name/close` | owner or admin | – | `200` lobby (permanent) |
| GET  | `/api/v1/lobbies/:name/members?page=&page_size=` | optional | – | `200` page of members (owner first) |
| GET  | `/api/v1/lobbies/:name/messages?before=&after=&limit=` | optional | – | `200` `{items, has_more}`, oldest first; see below |
| POST | `/api/v1/lobbies/:name/messages` | member | `content` (≤ 2000 chars) | `201` message |
| POST | `/api/v1/lobbies/:name/read` | member | `message_id?` | `204` (marks read up to it, or everything) |
| GET  | `/api/v1/lobbies/:name/events` | optional | – | SSE stream of the lobby: `message`, `closed` |
| POST | `/api/v1/ai/chat` | user | `message` (≤ 2000 chars) | `200` `{reply, model, cost_usd, usage}`; see below |
| POST | `/api/v1/translate` | user | `text` (≤ 200 chars), `from?` (default `en`), `to?` (default `fa`), `save?` (default true) | `200` `{card, translation, saved, existing, cost_usd, usage}`; see below |
| GET  | `/api/v1/flashcards?page=&page_size=` | user | – | `200` page of the user's cards, newest first |
| GET  | `/api/v1/flashcards/next` | user | – | `200` `{card, previews: {again, hard, good, easy} (seconds), counts: {new, learning, review}, upcoming: {count, next_at}}`; `card` is null when nothing is due |
| POST | `/api/v1/flashcards/:id/review` | owner | `rating` (1 again … 4 easy) | `200` like `/next`, plus `reviewed` (the answered card) |
| DELETE | `/api/v1/flashcards?term=` | user | – | `200` `{deleted}` (the user's cards with that term, any language) |
| GET  | `/api/v1/ai/usage` | user | – | `200` `{session: {requests, prompt_tokens, completion_tokens, cost_usd}, total_cost_usd, limit_usd}` |

"optional" auth means a token is used when sent (e.g. for `my_rating`); an invalid one is still rejected with `401`. Lists use `{"items": [...], "page", "page_size", "total"}` (`page_size` ≤ 100). Request bodies are capped at 1 MB.

A session is `{"token": "...", "token_type": "Bearer", "user": {...}}`. Errors are `{"error": {"code": "...", "message": "..."}}` with codes such as `invalid_request`, `validation_failed`, `invalid_credentials`, `email_not_verified`, `username_taken`, `email_taken`, `already_verified`, `invalid_code`, `code_expired`, `too_many_attempts`, `rate_limited`, `unauthorized`, `forbidden`, `not_found`, `internal_error`.

### Blog & key/value rules

- **Post IDs:** new IDs come from the `posts_id_seq` sequence. It continues after the highest numeric legacy ID, which replaces the Python in-memory counter.
- **Ratings:** one per user per post or comment (unique index). Rating again replaces the old value.
- **Comments:** only the author can edit a comment; the author or an admin can delete it. Creating comments is rate-limited per user (`COMMENT_RATE_LIMIT_PER_MINUTE`, default 5).
- **Key/value visibility:** a key is public or private. Private keys answer `404` to non-admins, the same as missing keys. The migration made the keys the frontend reads public (`about_me`, `cv`, `github`, `twitter`, `youtube`, `leetcode`, `codeforces`, `topcoder`). The legacy `email_template_*` rows stay private; templates are now built into the binary.

### Lobby rules

- **Names** are 3–32 lowercase letters, digits or dashes and unique forever (closed lobbies keep theirs). They are the lobby's handle in every path.
- **Limit:** a user owns at most 5 open lobbies; closing one frees a slot. Closing is permanent: nobody can post or join afterwards, but members can still read.
- **Visibility:** public lobbies can be read by anyone and written by members (anyone logged in can join). Private lobbies answer `404` to everyone but their members and admins; the owner or an admin invites users by username, which adds them at once.
- **The owner** can't leave; they close the lobby instead.
- **Unread:** each member has a read marker. Messages from others after it are unread. Joining starts with the history read; an invite leaves it unread. Posting marks everything up to your message as read. Lists sort by `last_activity_at`, the time of the latest message (or of creation).
- **Messages** are paginated by cursor, since new messages would shift page numbers: without parameters you get the newest `limit` (default 50, max 100) and `has_more` says whether older ones exist; `before=<id>` pages back from there; `after=<id>` returns what followed it (`has_more`: newer ones exist). Ids are ULIDs, so they sort by time. Posting is rate-limited per user (`LOBBY_MESSAGE_RATE_LIMIT_PER_MINUTE`, default 30).
- **Event streams** are [server-sent events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events) (`event: <name>` + JSON `data:`), opened with the usual `Authorization` header (browsers read them with `fetch`, since `EventSource` can't send headers). They start with a `ready` event and send a `: ping` comment every 25 s. Clients reconnect when a stream ends and fetch what they missed with `after=`. Events are kept in memory, which is fine while the API runs as a single instance.
- **nginx:** the API sends `X-Accel-Buffering: no`, so events aren't buffered. Idle streams stay open thanks to the pings, as long as `proxy_read_timeout` is above 25 s (the default is 60 s). With HTTP/1.1 to the upstream (`proxy_http_version 1.1;` and `proxy_set_header Connection "";`), nginx can also reuse connections. Serve the site to browsers over HTTP/2 (`http2 on;`): over HTTP/1.1 a browser opens at most 6 connections per site, and every open tab holds up to two streams (the user's notifications and the open lobby), so a few tabs would stall all other requests.

### AI rules

- **Provider:** `internal/ai` is a facade (`ai.Provider`); `internal/ai/openrouter` implements it for [OpenRouter](https://openrouter.ai) with `OPENROUTER_API_KEY`. Without a key the chat answers `503 ai_unavailable`. The model is `AI_MODEL` (default `openai/gpt-4.1-mini`; cheaper ones are listed in `.env.example`).
- **Prompt:** a system prompt filled from the user's row (username, name, admin or not, member since; never the email or phone, as the text goes to a third party), then the session's last `AI_HISTORY_MESSAGES` messages (default 20), then the question. Replies are capped at `AI_MAX_TOKENS` (default 800).
- **Sessions:** a session is a login token. Its questions and answers are kept in `ai_messages`, and what it spent in one `ai_session_costs` row (requests, tokens and `cost_usd`, as OpenRouter reports it), created on the first question and updated on each one. Both keep the token's id (a hash) without a foreign key, so costs stay after logout.
- **Limits:** every logged-in user can ask, `AI_RATE_LIMIT_PER_MINUTE` times a minute (default 10). Non-admins can spend `AI_MAX_COST_PER_USER_USD` over all their sessions (default 0.5; 0 = no cap), then get `403 ai_budget_exceeded`; admins have no cap (`limit_usd: null`). The check runs before each question, so the last one can go slightly over.
- **Waiting:** a reply can take up to `AI_TIMEOUT` (default 45 s; then `504 ai_timeout`). The handler extends its own write deadline past `HTTP_WRITE_TIMEOUT`, but nginx's `proxy_read_timeout` (default 60 s) must stay above `AI_TIMEOUT`. A user who gives up waiting still pays: the call continues, its cost is counted, and the unseen answer is not added to the history.
- **Errors:** `ai_timeout` (504), `ai_rejected` (422, e.g. moderated or too long), `ai_busy` (503, provider rate limit) and `ai_unavailable` (503: bad key, no credits, provider down). Details are logged, not returned.

### Flash card rules

- **Cards are private:** each belongs to the user who made it. Every query is scoped to its owner, and another user's card answers `404`.
- **Translating:** languages are codes or names (`en`, `English`, `fa`, `Persian`, `Farsi`, `de`, `Deutsch`, …; other names go to the AI as written). The card is always for the side that isn't Persian, explained in Persian; when neither side is Persian, it's for the `to` language (the one being learned). The AI (the same `ai.Service`, so the same per-session cost rows, budget and rate limit as the chat) answers in JSON: term, translation, grammar (article and plural for German nouns), IPA, a "sounds like" respelling, the meaning in Persian, usage phrases, synonyms, antonyms, a tip and examples with Persian translations. An invalid answer is retried once, then `502 ai_bad_answer`. A word the user already has (by term, or by the text it was translated from) is returned without calling the AI, for free. `save: false` translates without making a card.
- **Studying** follows Anki's SM-2 with its default options: learning steps 1 m and 10 m, graduating interval 1 day, easy interval 4 days, starting ease 250 % (Again −20, Hard −15, Easy +15 points; at least 130 %), Hard ×1.2, Easy bonus ×1.3, lapses relearn in 10 m and restart at 1 day. `/next` serves due learning cards, then today's reviews, then new cards (`FLASHCARD_NEW_PER_DAY` a day, default 20; days are UTC), then learning cards due within 20 minutes. `counts` are the cards left today, so a card that finishes learning leaves them until its day comes; `upcoming` has the number of reviews scheduled for after today and the start of the first one's day (`next_at`, null without any). Every answer is logged in `flashcard_reviews`.

### Auth rules

- **Passwords:** bcrypt (cost 12), 8–72 bytes. Hashes written by the Python backend verify unchanged.
- **Tokens:** 32 random bytes. Only their SHA-256 is stored (`tokens.id`), one row per device. A token expires after `AUTH_TOKEN_IDLE_TTL` (3h) unused and `AUTH_TOKEN_MAX_TTL` (30d) after login. Its last-used time is written at most once a minute.
- **Codes:** 6 digits from `crypto/rand`, valid 15 minutes, 5 wrong attempts per code. Only the latest code counts. At most one code per minute and 5 per hour per user and purpose. Email-verification and password-reset codes are separate.
- **No user enumeration:** login returns the same error for an unknown user and a wrong password (with equal bcrypt work), and `resend-code` / `password/forgot` always answer `202`.
- **Rate limit:** every `/auth` route is rate-limited per client IP (`AUTH_RATE_LIMIT_PER_MINUTE`, in-memory, single instance). Behind a reverse proxy, set `HTTP_TRUSTED_PROXIES` so the real client IP is used.
- **Cutover:** tokens issued by the Python backend are plaintext and won't match. Users log in once again.

## Testing

```sh
make test               # unit tests; Postgres tests are skipped
make db-up
make test-integration   # everything, each test in its own throwaway schema
```

## Configuration

All configuration comes from environment variables. See [`.env.example`](.env.example). In production, `MAIL_DRIVER` must be `smtp`.

### Email (Resend)

The VPS can't run a mail server, so email goes through [Resend](https://resend.com)'s SMTP relay using the built-in SMTP driver. No provider-specific code is needed, and switching providers only means changing these variables. Outbound port 587 must be open on the server (check with `nc -vz smtp.resend.com 587`).

1. In Resend, add and verify the domain `0xespace.com`: add the SPF/DKIM DNS records it shows. Without this, mail is rejected or lands in spam.
2. Create an API key with "Sending access".
3. Set in the server's `.env`:

```sh
MAIL_DRIVER=smtp
MAIL_FROM=0xespace <no-reply@0xespace.com>   # must be on the verified domain
SMTP_HOST=smtp.resend.com
SMTP_PORT=587
SMTP_TLS=starttls
SMTP_USERNAME=resend
SMTP_PASSWORD=re_xxxxxxxx                    # the API key; keep it out of git
# docker compose points SMTP_HOST/PORT/TLS at Mailpit unless these are set:
COMPOSE_SMTP_HOST=smtp.resend.com
COMPOSE_SMTP_PORT=587
COMPOSE_SMTP_TLS=starttls
```

4. Check delivery: `docker compose run --rm api mail test you@example.com`.

If the provider ever blocks SMTP, the alternative is an HTTPS API driver (port 443) next to the SMTP one in `internal/mail`.

## Database & migrations

- Migrations live in `migrations/` as plain SQL and are embedded in the binary.
- `00001_baseline.sql` recreates the schema inherited from the Python backend. It is **idempotent**: on the existing production DB it creates nothing except goose's `goose_db_version` table. Its *down* step refuses to run.
- GORM never alters the schema (no `AutoMigrate`).
- Timestamps are `timestamp without time zone` holding UTC. The connection pins `timezone=UTC`.
- The legacy `alembic_version` table is left untouched. Drop it once the Python backend is retired.

New migration: `make migrate-new name=add_post_slug` (or `api migrate create add_post_slug`).

## Layout

```
cmd/api/                 entrypoint
internal/auth/           register, verify, login, tokens, codes, password reset
internal/user/           user model, repository, /users endpoints
internal/post/           posts
internal/comment/        comments on posts
internal/rating/         1-5 ratings of posts and comments, aggregates
internal/kv/             key/value site content (generals table)
internal/lobby/          lobbies, members, messages, SSE hub
internal/ai/             AI facade (Provider), chat history, session costs, /ai endpoints
internal/ai/openrouter/  OpenRouter provider
internal/flashcard/      translator, per-user cards, Anki SM-2 scheduler, /translate and /flashcards endpoints
internal/httpx/          JSON error format and binding helpers
internal/ratelimit/      in-memory rate limiter, per IP or per user
internal/testutil/       throwaway-schema Postgres for integration tests
internal/cli/            cobra commands (serve, migrate, mail, ...)
internal/config/         env-based configuration
internal/platform/       database, logger
internal/server/         gin router, middleware (request id, logging, recovery, CORS)
internal/mail/           Mailer interface (smtp | log) + embedded HTML templates
migrations/              goose SQL migrations
deploy/postgres/         standalone Postgres compose project
```

Each feature gets its own package (`internal/auth`, `internal/post`, …) containing a model, repository, service and handler.

## Production: existing database

Production keeps its existing `space-postgres` container (started outside compose). The API doesn't need it recreated. Attach the container to the shared network under the `postgres` alias; this needs no restart and doesn't touch data:

```sh
docker network create 0xespace
docker network connect --alias postgres 0xespace space-postgres
```

The container keeps its other networks and its `127.0.0.1:5432` binding. The attachment survives restarts and is lost only if the container is recreated. Undo it with `docker network disconnect 0xespace space-postgres`.

> **Do not run `make db-up` on the server.** `deploy/postgres` is for dev machines and fresh installs. On the server it would start a second, empty Postgres that conflicts on port 5432.

### Cutover

1. Back up the DB: `docker exec space-postgres pg_dump -U <user> -Fc <db> > backup-$(date +%F).dump`.
2. In `.env`, set `APP_ENV=production` and `DB_USER` / `DB_PASSWORD` / `DB_NAME` to the real values.
3. Configure mail via Resend (see [Email](#email-resend)).
4. `make up`. The `migrate` service runs first and only adds the `goose_db_version` table.
5. Check `curl localhost:8080/readyz`.
