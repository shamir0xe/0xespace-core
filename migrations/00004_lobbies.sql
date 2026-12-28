-- Lobbies: chat rooms with members and messages. A lobby is public (anyone can
-- read, members can write) or private (members only); closing is permanent.

-- +goose Up
CREATE TABLE IF NOT EXISTS lobbies (
    id               character varying PRIMARY KEY,
    name             character varying NOT NULL,
    owner_id         character varying NOT NULL REFERENCES users (id),
    is_private       boolean NOT NULL DEFAULT false,
    closed_at        timestamp without time zone,
    -- The latest message, or the creation time; lists are sorted by it.
    last_activity_at timestamp without time zone NOT NULL,
    created_at       timestamp without time zone NOT NULL,
    updated_at       timestamp without time zone NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_lobbies_name ON lobbies (name);
CREATE INDEX IF NOT EXISTS ix_lobbies_owner_open ON lobbies (owner_id) WHERE closed_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_lobbies_activity ON lobbies (last_activity_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS lobby_members (
    lobby_id     character varying NOT NULL REFERENCES lobbies (id) ON DELETE CASCADE,
    user_id      character varying NOT NULL REFERENCES users (id),
    -- Messages up to and including this id have been read ('' = none).
    last_read_id character varying NOT NULL DEFAULT '',
    joined_at    timestamp without time zone NOT NULL,
    PRIMARY KEY (lobby_id, user_id)
);
CREATE INDEX IF NOT EXISTS ix_lobby_members_user ON lobby_members (user_id);

-- Ids are ULIDs, so they sort by time and serve as pagination cursors.
CREATE TABLE IF NOT EXISTS lobby_messages (
    id         character varying PRIMARY KEY,
    lobby_id   character varying NOT NULL REFERENCES lobbies (id) ON DELETE CASCADE,
    user_id    character varying NOT NULL REFERENCES users (id),
    content    character varying NOT NULL,
    created_at timestamp without time zone NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_lobby_messages_lobby ON lobby_messages (lobby_id, id);

-- +goose Down
DROP TABLE IF EXISTS lobby_messages;
DROP TABLE IF EXISTS lobby_members;
DROP TABLE IF EXISTS lobbies;
