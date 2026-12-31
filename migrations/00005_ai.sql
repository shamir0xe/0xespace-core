-- AI chat: each login session's conversation, and what it cost. token_id is the
-- tokens row's id (a hash, not the bearer token), without a foreign key: tokens
-- are deleted on logout and expiry, and the costs have to stay.

-- +goose Up
CREATE TABLE IF NOT EXISTS ai_session_costs (
    id                character varying PRIMARY KEY,
    user_id           character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_id          character varying NOT NULL,
    -- The model of the latest request.
    model             character varying NOT NULL,
    requests          integer NOT NULL DEFAULT 0,
    prompt_tokens     bigint NOT NULL DEFAULT 0,
    completion_tokens bigint NOT NULL DEFAULT 0,
    cost_usd          numeric(14, 8) NOT NULL DEFAULT 0,
    created_at        timestamp without time zone NOT NULL,
    updated_at        timestamp without time zone NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_ai_session_costs_token ON ai_session_costs (token_id);
CREATE INDEX IF NOT EXISTS ix_ai_session_costs_user ON ai_session_costs (user_id);

CREATE TABLE IF NOT EXISTS ai_messages (
    id         character varying PRIMARY KEY,
    user_id    character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    token_id   character varying NOT NULL,
    role       character varying NOT NULL CHECK (role IN ('user', 'assistant')),
    content    text NOT NULL,
    created_at timestamp without time zone NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_ai_messages_token ON ai_messages (token_id, id);

-- +goose Down
DROP TABLE IF EXISTS ai_messages;
DROP TABLE IF EXISTS ai_session_costs;
