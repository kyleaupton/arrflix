-- name: CreateAPIToken :one
INSERT INTO api_token (user_id, name, preset, secret_hash, expires_at)
VALUES (sqlc.arg(user_id), sqlc.arg(name), sqlc.arg(preset), sqlc.arg(secret_hash), sqlc.narg(expires_at))
RETURNING *;

-- GetAPIToken finds a token whatever its state, revoked and expired included.
-- name: GetAPIToken :one
SELECT * FROM api_token WHERE id = $1;

-- GetAPITokenForUserForUpdate owner-scopes a read and locks the row: a token
-- that isn't the user's is not found.
-- name: GetAPITokenForUserForUpdate :one
SELECT * FROM api_token
WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id)
FOR UPDATE;

-- name: ListAPITokensByUser :many
SELECT * FROM api_token
WHERE user_id = $1
ORDER BY created_at DESC, id DESC;

-- name: RenameAPIToken :one
UPDATE api_token SET name = sqlc.arg(name)
WHERE id = sqlc.arg(id)
RETURNING *;

-- RevokeActiveAPITokens ends the user's tokens that are still active: not
-- revoked and not expired. ids NULL means all of them. It returns the ids it
-- ended, so revoking a token that has already ended returns none.
-- name: RevokeActiveAPITokens :many
UPDATE api_token SET revoked_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND (sqlc.narg(ids)::uuid[] IS NULL OR id = ANY(sqlc.narg(ids)::uuid[]))
  AND revoked_at IS NULL
  AND (expires_at IS NULL OR expires_at > now())
RETURNING id;

-- TouchAPITokenLastUsed records a use at most once a minute, so a busy token
-- doesn't write on every request.
-- name: TouchAPITokenLastUsed :exec
UPDATE api_token SET last_used_at = now()
WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- DeleteTerminalAPITokens deletes tokens revoked or expired before the cutoff.
-- An active token has no revoked_at and a NULL or future expires_at, so it
-- never matches.
-- name: DeleteTerminalAPITokens :execrows
DELETE FROM api_token
WHERE COALESCE(revoked_at, expires_at) < sqlc.arg(before);
