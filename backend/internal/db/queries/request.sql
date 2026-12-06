-- Requests: the frozen user-intent artifact.

-- CreateRequest inserts a request in either the pending state (no decision yet)
-- or, on the auto-approve path, the approved state with decision provenance. The
-- decided_* args are NULL for a pending request and stamped for the auto path.
-- name: CreateRequest :one
INSERT INTO request (
  requested_by, tmdb_id, type, tier, status, scope_rule,
  decided_by, decided_at, decision_auto
)
VALUES (
  sqlc.arg(requested_by),
  sqlc.arg(tmdb_id),
  sqlc.arg(type),
  sqlc.arg(tier),
  sqlc.arg(status),
  sqlc.arg(scope_rule),
  sqlc.narg(decided_by),
  sqlc.narg(decided_at),
  sqlc.narg(decision_auto)
)
RETURNING *;

-- name: GetRequest :one
SELECT * FROM request
WHERE id = $1;

-- ListRequestsByIDs fetches a set of requests in one read. IDs with no row are
-- simply absent from the result.
-- name: ListRequestsByIDs :many
SELECT * FROM request
WHERE id = ANY(sqlc.arg(ids)::uuid[]);

-- FindPendingRequestForUser returns the caller's still-pending request for a
-- title (tmdb id + type), if any. The acquisition-status endpoint joins this so
-- a focus page shows the Pending badge without pulling the user's whole request
-- list. Most-recent first, at most one row.
-- name: FindPendingRequestForUser :one
SELECT * FROM request
WHERE requested_by = sqlc.arg(requested_by)
  AND tmdb_id = sqlc.arg(tmdb_id)
  AND type = sqlc.arg(type)
  AND status = 'pending'
ORDER BY created_at DESC
LIMIT 1;

-- ListRequests joins app_user so the list carries the requester's display name.
-- An approver need not hold admin.users.manage, which the users endpoint
-- requires to resolve names; the join makes the queue self-sufficient. Write-path
-- queries stay bare — the UI refetches this joined list after any mutation.
-- name: ListRequests :many
SELECT request.*, app_user.username AS requester_name
FROM request
JOIN app_user ON app_user.id = request.requested_by
ORDER BY request.created_at DESC;

-- SetRequestApproved and SetRequestDenied are compare-and-swaps from 'pending':
-- of two concurrent decisions on one request only the first to write matches a
-- row; the other matches none (pgx.ErrNoRows) and leaves the winner's decision
-- standing.
-- name: SetRequestApproved :one
UPDATE request
SET status = 'approved',
    decided_by = sqlc.arg(decided_by),
    decided_at = now(),
    decision_auto = false,
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'pending'
RETURNING *;

-- name: SetRequestSpawned :one
UPDATE request
SET status = 'spawned',
    spawned_tracking_id = sqlc.arg(spawned_tracking_id),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: SetRequestDenied :one
UPDATE request
SET status = 'denied',
    denied_reason = sqlc.arg(denied_reason),
    decided_by = sqlc.arg(decided_by),
    decided_at = now(),
    decision_auto = false,
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'pending'
RETURNING *;

-- SetRequestCanceled records a withdrawal: decision_auto is left NULL (a cancel
-- is neither an auto nor a manual approve/deny decision). Like the decisions it
-- is a compare-and-swap, from the statuses the withdrawal checked: a request that
-- moved on in between (approved, denied, spawned) matches no row
-- (pgx.ErrNoRows), so the withdrawal can't overwrite it.
-- name: SetRequestCanceled :one
UPDATE request
SET status = 'canceled',
    decided_by = sqlc.arg(decided_by),
    decided_at = now(),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = ANY(sqlc.arg(from_statuses)::text[])
RETURNING *;

-- FindLatestRequestForUser returns the caller's most recent request for a title
-- (tmdb id + type) whatever its status. The title-status projection folds the
-- request into the headline state, and needs denied as well as pending — a
-- denial is something the requester must be told about, not just a pending wait.
-- name: FindLatestRequestForUser :one
SELECT * FROM request
WHERE requested_by = sqlc.arg(requested_by)
  AND tmdb_id = sqlc.arg(tmdb_id)
  AND type = sqlc.arg(type)
ORDER BY created_at DESC
LIMIT 1;
