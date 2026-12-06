-- api_token is a credential a user creates for an agent or script. The wire
-- token is "arrflix_pat_<id>_<secret>"; only sha256(secret) is stored, so a
-- database read can never reconstruct a usable token. The middleware looks a
-- token up by id and compares the hash on every request, so revoking, expiry
-- and a disabled user take effect on the next request.
--
-- preset names a key set defined in code (internal/authz); a token can do what
-- both its user and its preset allow. scopes is reserved for a later custom
-- preset and is NULL for every preset that exists today.
--
-- expires_at NULL means the token never expires. Revoked and expired rows are
-- kept (and listed) until the sweeper deletes them; the durable record of a
-- token's lifecycle is activity_event.
CREATE TABLE IF NOT EXISTS api_token (
  id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  user_id      UUID NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  name         TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 64),
  preset       TEXT NOT NULL CHECK (preset IN ('read_only', 'full')),
  scopes       TEXT[],
  secret_hash  BYTEA NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_used_at TIMESTAMPTZ,
  expires_at   TIMESTAMPTZ,
  revoked_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_api_token_user ON api_token (user_id);

-- An event can be attributed to a token.
ALTER TABLE activity_event DROP CONSTRAINT IF EXISTS activity_event_via_credential_check;
ALTER TABLE activity_event ADD CONSTRAINT activity_event_via_credential_check
  CHECK (via_credential IN ('none', 'session', 'system', 'token'));

INSERT INTO permission (key, description) VALUES
  ('api_tokens.manage.own', 'Create and manage your own API tokens'),
  ('api_tokens.manage.any', 'List and revoke any user''s API tokens')
ON CONFLICT (key) DO NOTHING;

INSERT INTO permission_grant (subject_type, subject_id, permission_key, effect)
SELECT 'role', r.id, p.key, 'allow' FROM role r, permission p
WHERE r.name = 'admin' AND p.key IN ('api_tokens.manage.own', 'api_tokens.manage.any')
ON CONFLICT DO NOTHING;
