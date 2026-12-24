-- SSO accounts are found by who the provider says they are (issuer + subject), not by a user name (FR-S02).
-- NULL = not linked · '' = an administrator allowed it, the next SSO login with this name binds · else bound.
ALTER TABLE users ADD COLUMN oidc_identity TEXT;
UPDATE users SET oidc_identity = '' WHERE auth_source = 'oidc'; -- created by SSO: bind on their next login
CREATE UNIQUE INDEX ux_users_oidc_identity ON users (oidc_identity) WHERE oidc_identity <> '';
