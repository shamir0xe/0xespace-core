-- Verification codes get a purpose (email verification vs password reset) and an
-- expiry. Several codes per user are kept to enforce the hourly resend limit.
-- Legacy rows default to email_verification and have no expiry (treated as expired).

-- +goose Up
ALTER TABLE verifications ADD COLUMN IF NOT EXISTS purpose character varying NOT NULL DEFAULT 'email_verification';
ALTER TABLE verifications ADD COLUMN IF NOT EXISTS expires_at timestamp without time zone;
CREATE INDEX IF NOT EXISTS ix_verifications_user_purpose ON verifications (user_id, purpose, created_at);
CREATE INDEX IF NOT EXISTS ix_tokens_user_id ON tokens (user_id);

-- +goose Down
DROP INDEX IF EXISTS ix_tokens_user_id;
DROP INDEX IF EXISTS ix_verifications_user_purpose;
ALTER TABLE verifications DROP COLUMN IF EXISTS expires_at;
ALTER TABLE verifications DROP COLUMN IF EXISTS purpose;
