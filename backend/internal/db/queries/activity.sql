-- name: InsertActivityEvent :one
-- Append one activity event. occurred_at is left to its clock_timestamp()
-- default and returned so the caller can copy it onto the subject rows.
INSERT INTO activity_event (
  kind, actor_user_id, actor_label,
  via_credential, via_credential_id, via_credential_label, via_door, via_client,
  summary, data, evidence_type, evidence_id, batch_id, undoes_batch_id
) VALUES (
  sqlc.arg(kind), sqlc.narg(actor_user_id), sqlc.narg(actor_label),
  sqlc.arg(via_credential), sqlc.narg(via_credential_id), sqlc.narg(via_credential_label),
  sqlc.arg(via_door), sqlc.narg(via_client),
  sqlc.arg(summary), sqlc.arg(data), sqlc.narg(evidence_type), sqlc.narg(evidence_id),
  sqlc.narg(batch_id), sqlc.narg(undoes_batch_id)
)
RETURNING id, occurred_at;

-- name: InsertActivityEventSubjects :exec
-- Attach an event's subjects in one statement. The three arrays are parallel:
-- element i of each describes subject i.
INSERT INTO activity_event_subject (event_id, subject_type, subject_id, role, occurred_at)
SELECT sqlc.arg(event_id)::uuid,
       unnest(sqlc.arg(subject_types)::text[]),
       unnest(sqlc.arg(subject_ids)::text[]),
       unnest(sqlc.arg(roles)::text[]),
       sqlc.arg(occurred_at)::timestamptz;

-- name: ListActivityEvents :many
-- Events newest first, every filter optional and ANDed. The cursor is the
-- (occurred_at, id) of the last row of the previous page; rows strictly after
-- it in (occurred_at DESC, id DESC) order are returned. A subject filter uses
-- ListActivityEventsBySubject instead.
SELECT e.*
FROM activity_event e
WHERE (sqlc.narg(actor_user_id)::uuid IS NULL OR e.actor_user_id = sqlc.narg(actor_user_id)::uuid)
  AND (sqlc.narg(batch_id)::uuid IS NULL OR e.batch_id = sqlc.narg(batch_id)::uuid)
  AND (sqlc.narg(kind_prefix)::text IS NULL OR starts_with(e.kind, sqlc.narg(kind_prefix)::text))
  AND (sqlc.narg(kind_families)::text[] IS NULL OR split_part(e.kind, '.', 1) = ANY(sqlc.narg(kind_families)::text[]))
  AND (sqlc.narg(occurred_from)::timestamptz IS NULL OR e.occurred_at >= sqlc.narg(occurred_from)::timestamptz)
  AND (sqlc.narg(occurred_before)::timestamptz IS NULL OR e.occurred_at < sqlc.narg(occurred_before)::timestamptz)
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (e.occurred_at, e.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ListActivityEventsBySubject :many
-- One entity's timeline: the same filters as ListActivityEvents, driven from
-- activity_event_subject so the (subject_type, subject_id, occurred_at DESC,
-- event_id DESC) index serves the order and the cursor. The subject row's
-- occurred_at and event_id equal the event's, so the cursor is interchangeable
-- with ListActivityEvents'.
SELECT e.*
FROM activity_event_subject s
JOIN activity_event e ON e.id = s.event_id
WHERE s.subject_type = sqlc.arg(subject_type)::text
  AND s.subject_id = sqlc.arg(subject_id)::text
  AND (sqlc.narg(actor_user_id)::uuid IS NULL OR e.actor_user_id = sqlc.narg(actor_user_id)::uuid)
  AND (sqlc.narg(batch_id)::uuid IS NULL OR e.batch_id = sqlc.narg(batch_id)::uuid)
  AND (sqlc.narg(kind_prefix)::text IS NULL OR starts_with(e.kind, sqlc.narg(kind_prefix)::text))
  AND (sqlc.narg(kind_families)::text[] IS NULL OR split_part(e.kind, '.', 1) = ANY(sqlc.narg(kind_families)::text[]))
  AND (sqlc.narg(occurred_from)::timestamptz IS NULL OR s.occurred_at >= sqlc.narg(occurred_from)::timestamptz)
  AND (sqlc.narg(occurred_before)::timestamptz IS NULL OR s.occurred_at < sqlc.narg(occurred_before)::timestamptz)
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (s.occurred_at, s.event_id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY s.occurred_at DESC, s.event_id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ListActivityEventSubjects :many
-- The subjects of a page of events, primary first within each event.
SELECT event_id, subject_type, subject_id, role
FROM activity_event_subject
WHERE event_id = ANY(sqlc.arg(event_ids)::uuid[])
ORDER BY event_id, (role = 'primary') DESC, subject_type, subject_id;

-- name: LockBatch :exec
-- A batch isn't a row, so its lock is an advisory one.
SELECT pg_advisory_xact_lock(hashtextextended('activity_batch:' || (sqlc.arg(batch_id)::uuid)::text, 0));

-- name: ListActivityEventsByBatch :many
-- Every event of one batch, oldest first.
SELECT * FROM activity_event
WHERE batch_id = sqlc.arg(batch_id)::uuid
ORDER BY occurred_at, id;

-- name: GetLatestUndoOfBatch :one
-- The newest event an undo of the batch recorded.
SELECT * FROM activity_event
WHERE undoes_batch_id = sqlc.arg(batch_id)::uuid
ORDER BY occurred_at DESC, id DESC
LIMIT 1;

-- name: PruneActivityEvents :execrows
-- Delete events of the given kinds that occurred before before. Their subject
-- rows cascade.
DELETE FROM activity_event
WHERE kind = ANY(sqlc.arg(kinds)::text[])
  AND occurred_at < sqlc.arg(before)::timestamptz;
