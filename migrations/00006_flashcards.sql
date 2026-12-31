-- Flash cards: each user's own vocabulary cards (filled in by the AI) and their
-- review history. Scheduling follows Anki's SM-2: state, step, ease, interval, due.

-- +goose Up
CREATE TABLE IF NOT EXISTS flashcards (
    id               character varying PRIMARY KEY,
    user_id          character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- The card's language (the front); the back is always Persian.
    lang             character varying NOT NULL,
    term             character varying NOT NULL,
    -- lower(term): one card per term, language and user.
    term_key         character varying NOT NULL,
    -- What was translated, so translating it again finds the card.
    source_lang      character varying NOT NULL,
    source_text      character varying NOT NULL,
    content          jsonb NOT NULL,
    state            character varying NOT NULL CHECK (state IN ('new', 'learning', 'review', 'relearning')),
    step             integer NOT NULL DEFAULT 0,
    ease             double precision NOT NULL,
    interval_days    integer NOT NULL DEFAULT 0,
    due_at           timestamp without time zone NOT NULL,
    reps             integer NOT NULL DEFAULT 0,
    lapses           integer NOT NULL DEFAULT 0,
    last_reviewed_at timestamp without time zone,
    created_at       timestamp without time zone NOT NULL,
    updated_at       timestamp without time zone NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS ux_flashcards_term ON flashcards (user_id, lang, term_key);
CREATE INDEX IF NOT EXISTS ix_flashcards_source ON flashcards (user_id, source_lang, lower(source_text));
CREATE INDEX IF NOT EXISTS ix_flashcards_due ON flashcards (user_id, state, due_at);

CREATE TABLE IF NOT EXISTS flashcard_reviews (
    id            character varying PRIMARY KEY,
    card_id       character varying NOT NULL REFERENCES flashcards (id) ON DELETE CASCADE,
    user_id       character varying NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    rating        smallint NOT NULL CHECK (rating BETWEEN 1 AND 4),
    prev_state    character varying NOT NULL,
    state         character varying NOT NULL,
    interval_days integer NOT NULL,
    ease          double precision NOT NULL,
    due_at        timestamp without time zone NOT NULL,
    reviewed_at   timestamp without time zone NOT NULL
);
CREATE INDEX IF NOT EXISTS ix_flashcard_reviews_user ON flashcard_reviews (user_id, reviewed_at);

-- +goose Down
DROP TABLE IF EXISTS flashcard_reviews;
DROP TABLE IF EXISTS flashcards;
