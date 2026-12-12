DROP TABLE password_resets;
DROP INDEX refresh_tokens_token_hash_idx;
ALTER TABLE refresh_tokens DROP COLUMN session_version;
ALTER TABLE users DROP COLUMN session_version;
