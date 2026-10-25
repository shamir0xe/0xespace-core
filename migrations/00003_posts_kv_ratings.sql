-- Posts get a real ID sequence (replacing the Python in-memory counter), the
-- key/value store gets public/private keys, and ratings become one per user.

-- +goose Up
-- Continue after the highest numeric post id; legacy non-numeric ids are ignored.
CREATE SEQUENCE IF NOT EXISTS posts_id_seq OWNED BY posts.id;
SELECT setval(
    'posts_id_seq',
    GREATEST(COALESCE((SELECT max(id::bigint) FROM posts WHERE id ~ '^[0-9]{1,18}$'), 0), 1),
    EXISTS (SELECT 1 FROM posts WHERE id ~ '^[0-9]{1,18}$')
);
ALTER TABLE posts ALTER COLUMN id SET DEFAULT nextval('posts_id_seq')::text;

-- Only keys the frontend reads anonymously are public; everything else is admin-only.
ALTER TABLE generals ADD COLUMN IF NOT EXISTS is_public boolean NOT NULL DEFAULT false;
UPDATE generals SET is_public = true
WHERE key IN ('about_me', 'cv', 'github', 'twitter', 'youtube', 'leetcode', 'codeforces', 'topcoder');

-- One rating per user and item: keep each user's most recent rating.
DELETE FROM ratings r
USING ratings newer
WHERE r.user_id = newer.user_id
  AND r.ratingable_type = newer.ratingable_type
  AND r.ratingable_id = newer.ratingable_id
  AND (r.updated_at, r.id) < (newer.updated_at, newer.id);
CREATE UNIQUE INDEX IF NOT EXISTS ux_ratings_user_item ON ratings (user_id, ratingable_type, ratingable_id);
CREATE INDEX IF NOT EXISTS ix_ratings_item ON ratings (ratingable_type, ratingable_id);
CREATE INDEX IF NOT EXISTS ix_comments_post_id ON comments (post_id, created_at);

-- +goose Down
DROP INDEX IF EXISTS ix_comments_post_id;
DROP INDEX IF EXISTS ix_ratings_item;
DROP INDEX IF EXISTS ux_ratings_user_item;
ALTER TABLE generals DROP COLUMN IF EXISTS is_public;
ALTER TABLE posts ALTER COLUMN id DROP DEFAULT;
DROP SEQUENCE IF EXISTS posts_id_seq;
