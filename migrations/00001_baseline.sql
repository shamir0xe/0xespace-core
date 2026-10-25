-- Baseline: the schema inherited from the Python (SQLAlchemy/Alembic) backend.
--
-- Every statement is idempotent, so this is a no-op on the existing production
-- database and builds the full schema on an empty one. Object names match the
-- production dump exactly (Postgres default names for PKs/FKs, ix_* indexes).
-- The legacy alembic_version table is intentionally left untouched.

-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'ratingable_types' AND typnamespace = current_schema()::regnamespace) THEN
        CREATE TYPE ratingable_types AS ENUM ('post', 'comment');
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_type WHERE typname = 'verifiedby' AND typnamespace = current_schema()::regnamespace) THEN
        CREATE TYPE verifiedby AS ENUM ('EMAIL', 'PHONE');
    END IF;
END
$$;
-- +goose StatementEnd

CREATE TABLE IF NOT EXISTS users (
    username           character varying NOT NULL,
    password           bytea NOT NULL,
    name               character varying,
    email              character varying NOT NULL,
    phone              character varying,
    is_admin           boolean NOT NULL,
    updated_at         timestamp without time zone NOT NULL,
    created_at         timestamp without time zone NOT NULL,
    id                 character varying NOT NULL PRIMARY KEY,
    is_email_confirmed boolean DEFAULT false NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_users_created_at ON users (created_at);
CREATE INDEX IF NOT EXISTS ix_users_updated_at ON users (updated_at);
CREATE UNIQUE INDEX IF NOT EXISTS ix_users_email ON users (email);
CREATE UNIQUE INDEX IF NOT EXISTS ix_users_username ON users (username);

CREATE TABLE IF NOT EXISTS tokens (
    user_id    character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    updated_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    id         character varying NOT NULL PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS ix_tokens_created_at ON tokens (created_at);
CREATE INDEX IF NOT EXISTS ix_tokens_updated_at ON tokens (updated_at);

CREATE TABLE IF NOT EXISTS verifications (
    code       character varying NOT NULL,
    user_id    character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    by         verifiedby NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    id         character varying NOT NULL PRIMARY KEY,
    try_count  integer NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_verifications_created_at ON verifications (created_at);
CREATE INDEX IF NOT EXISTS ix_verifications_updated_at ON verifications (updated_at);

CREATE TABLE IF NOT EXISTS generals (
    key        character varying NOT NULL,
    value      character varying NOT NULL,
    user_id    character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    updated_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    id         character varying NOT NULL PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS ix_generals_created_at ON generals (created_at);
CREATE INDEX IF NOT EXISTS ix_generals_updated_at ON generals (updated_at);
CREATE UNIQUE INDEX IF NOT EXISTS ix_generals_key ON generals (key);

CREATE TABLE IF NOT EXISTS posts (
    user_id    character varying NOT NULL REFERENCES users (id),
    title      character varying NOT NULL,
    content    character varying NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    id         character varying NOT NULL PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS ix_posts_created_at ON posts (created_at);
CREATE INDEX IF NOT EXISTS ix_posts_updated_at ON posts (updated_at);

CREATE TABLE IF NOT EXISTS comments (
    content    character varying NOT NULL,
    user_id    character varying NOT NULL REFERENCES users (id),
    post_id    character varying NOT NULL REFERENCES posts (id),
    updated_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    id         character varying NOT NULL PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS ix_comments_created_at ON comments (created_at);
CREATE INDEX IF NOT EXISTS ix_comments_updated_at ON comments (updated_at);

CREATE TABLE IF NOT EXISTS ratings (
    value           integer NOT NULL,
    user_id         character varying NOT NULL REFERENCES users (id),
    ratingable_id   character varying NOT NULL,
    ratingable_type ratingable_types NOT NULL,
    updated_at      timestamp without time zone NOT NULL,
    created_at      timestamp without time zone NOT NULL,
    id              character varying NOT NULL PRIMARY KEY
);
CREATE INDEX IF NOT EXISTS ix_ratings_created_at ON ratings (created_at);
CREATE INDEX IF NOT EXISTS ix_ratings_updated_at ON ratings (updated_at);

-- +goose Down
-- Rolling back the baseline would drop production data, so refuse to do it.
-- +goose StatementBegin
DO $$
BEGIN
    RAISE EXCEPTION 'refusing to roll back the baseline migration';
END
$$;
-- +goose StatementEnd
