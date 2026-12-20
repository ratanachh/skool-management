-- Which IdP user each refresh token auth-service handed out belongs to, so a sign-out that also
-- sends an access token can check the refresh token is the caller's own without asking the IdP.
-- Only a SHA-256 hash of the token is kept, never the token. The table is platform-wide like users:
-- a token belongs to one IdP user, and the lookup is by the token's hash.
CREATE TABLE refresh_token_owners (
    token_hash  TEXT PRIMARY KEY,
    external_id TEXT NOT NULL,
    issued_at   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_refresh_token_owners_issued_at ON refresh_token_owners (issued_at);
