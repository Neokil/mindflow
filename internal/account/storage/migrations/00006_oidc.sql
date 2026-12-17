-- +goose Up
CREATE TABLE oidc_identities (
 user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 issuer TEXT NOT NULL,
 subject TEXT NOT NULL,
 UNIQUE(issuer,subject)
);

-- +goose Down
DROP TABLE oidc_identities;
