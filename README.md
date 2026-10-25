# 0xe-space-api

Go backend for [0xespace.com](https://0xespace.com). It replaces the Python `0xe-space-backend` and the `0xespace-backbone` mail service. It runs against the **same PostgreSQL database**, so existing users, passwords and posts keep working.

Stack: Go · gin · GORM (pgx) · goose · slog · go-mail · Docker (alpine)

## Quick start (Docker)

PostgreSQL is a **standalone** compose project (`deploy/postgres`), so stopping or redeploying the API never touches the database. It owns the shared `0xe-space` Docker network, and the API stack joins it.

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
| postgres | 127.0.0.1:5432         | `make db-up` | Postgres 17, data in the `0xe-space-pgdata` volume |
| api      | http://localhost:8080  | `make up`    | `/healthz` (liveness), `/readyz` (DB check) |
| mailpit  | http://localhost:8025  | `make up`    | catches every email sent in development     |

The one-shot `migrate` service runs `api migrate up` before `api` starts. If Postgres isn't up, `make up` fails with `network 0xe-space declared as external, but could not be found`.

To use a Postgres that isn't on the `0xe-space` network (e.g. a managed DB), set `COMPOSE_DB_HOST` and `DB_PORT` in `.env`. The `0xe-space` network must still exist (`docker network create 0xe-space`).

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

## Configuration

All configuration comes from environment variables. See [`.env.example`](.env.example). In production, `MAIL_DRIVER` must be `smtp`.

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
docker network create 0xe-space
docker network connect --alias postgres 0xe-space space-postgres
```

The container keeps its other networks and its `127.0.0.1:5432` binding. The attachment survives restarts and is lost only if the container is recreated. Undo it with `docker network disconnect 0xe-space space-postgres`.

> **Do not run `make db-up` on the server.** `deploy/postgres` is for dev machines and fresh installs. On the server it would start a second, empty Postgres that conflicts on port 5432.

### Cutover

1. Back up the DB: `docker exec space-postgres pg_dump -U <user> -Fc <db> > backup-$(date +%F).dump`.
2. In `.env`, set `APP_ENV=production` and `DB_USER` / `DB_PASSWORD` / `DB_NAME` to the real values.
3. Set `MAIL_DRIVER=smtp` and `SMTP_*` to the mail server the old backbone used through the `mail` command.
4. `make up`. The `migrate` service runs first and only adds the `goose_db_version` table.
5. Check `curl localhost:8080/readyz`.
