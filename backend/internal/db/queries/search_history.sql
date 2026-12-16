-- search_run, search_run_release and the want's search counters. See
-- migration 0050.

-- name: LockWantForSearchRun :one
-- Lock the want so two runs of it can't both compare against the same
-- previous run.
SELECT id FROM want WHERE id = sqlc.arg(id)::uuid FOR UPDATE;

-- name: GetLatestSearchRunForWant :one
SELECT * FROM search_run
WHERE want_id = sqlc.arg(want_id)::uuid
ORDER BY started_at DESC, id DESC
LIMIT 1;

-- name: GetSearchRun :one
SELECT * FROM search_run WHERE id = sqlc.arg(id)::uuid;

-- name: InsertSearchRun :exec
INSERT INTO search_run (
  id, want_id, media_item_id, quality_profile_id, started_at, finished_at,
  query, outcome, outcome_detail,
  result_count, runner_up_count, rejected_count, excluded_count,
  fingerprint, same_as_run_id
) VALUES (
  sqlc.arg(id)::uuid, sqlc.arg(want_id)::uuid, sqlc.arg(media_item_id)::uuid,
  sqlc.narg(quality_profile_id)::uuid,
  sqlc.arg(started_at)::timestamptz, sqlc.arg(finished_at)::timestamptz,
  sqlc.arg(query)::jsonb, sqlc.arg(outcome)::text, sqlc.narg(outcome_detail)::text,
  sqlc.arg(result_count)::int, sqlc.arg(runner_up_count)::int,
  sqlc.arg(rejected_count)::int, sqlc.arg(excluded_count)::int,
  sqlc.arg(fingerprint)::bytea, sqlc.narg(same_as_run_id)::uuid
);

-- name: InsertSearchRunReleases :exec
-- Write every release of one run in one statement. releases is a JSON array
-- of objects keyed by column name; absent or null keys store NULL.
INSERT INTO search_run_release (
  run_id, indexer_id, indexer_name, guid, title, size, protocol,
  grouping, parsed, verdict, stage, gate, detail, score
)
SELECT
  sqlc.arg(run_id)::uuid,
  x.indexer_id, x.indexer_name, x.guid, x.title, x.size, x.protocol,
  x.grouping, x.parsed, x.verdict, x.stage, x.gate, x.detail, x.score
FROM jsonb_to_recordset(sqlc.arg(releases)::jsonb) AS x(
  indexer_id bigint, indexer_name text, guid text, title text, size bigint,
  protocol text, grouping text, parsed jsonb, verdict text, stage text,
  gate text, detail text, score int
);

-- name: ListSearchRunReleases :many
-- A run's releases: the pick first, then runners-up, rejects and exclusions,
-- each best score first.
SELECT * FROM search_run_release
WHERE run_id = sqlc.arg(run_id)::uuid
ORDER BY
  CASE verdict WHEN 'grabbed' THEN 0 WHEN 'runner_up' THEN 1 WHEN 'rejected' THEN 2 ELSE 3 END,
  score DESC NULLS LAST, indexer_id, guid;

-- name: ListSearchRunHolders :many
-- A want's runs that hold release rows of their own, newest first. The cursor
-- is the (started_at, id) of the previous page's last row.
SELECT * FROM search_run
WHERE want_id = sqlc.arg(want_id)::uuid
  AND same_as_run_id IS NULL
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (started_at, id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY started_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ListIndexerSearchOutcomesBySearch :many
SELECT * FROM indexer_search_outcome
WHERE search_id = sqlc.arg(search_id)::uuid
ORDER BY indexer_id, id;

-- name: IncrementWantSearchCount :exec
UPDATE want
SET search_count      = search_count + 1,
    first_searched_at = COALESCE(first_searched_at, sqlc.arg(searched_at)::timestamptz),
    last_searched_at  = sqlc.arg(searched_at)::timestamptz
WHERE id = sqlc.arg(id)::uuid;

-- name: GetWantSearchCounters :one
SELECT search_count, first_searched_at, last_searched_at FROM want
WHERE id = sqlc.arg(id)::uuid;

-- name: PruneSearchRunReleases :execrows
-- Delete the release rows retention no longer keeps, and mark their runs.
-- A run's rows go when a later run of the same want holding rows of its own
-- started before superseded_before, or, for a grab, when the run started
-- before grabbed_before. The rows the latest run of a want that isn't
-- available, failed or canceled reads are never deleted.
WITH protected AS (
  SELECT COALESCE(l.same_as_run_id, l.id) AS run_id
  FROM want w
  CROSS JOIN LATERAL (
    SELECT sr.id, sr.same_as_run_id FROM search_run sr
    WHERE sr.want_id = w.id
    ORDER BY sr.started_at DESC, sr.id DESC
    LIMIT 1
  ) l
  WHERE w.status NOT IN ('available', 'failed', 'canceled')
),
expired AS (
  SELECT r.id FROM search_run r
  WHERE r.same_as_run_id IS NULL
    AND r.releases_pruned_at IS NULL
    AND r.id NOT IN (SELECT run_id FROM protected)
    AND (
      (r.outcome = 'grabbed' AND r.started_at < sqlc.arg(grabbed_before)::timestamptz)
      OR (r.outcome <> 'grabbed' AND EXISTS (
        SELECT 1 FROM search_run n
        WHERE n.want_id = r.want_id
          AND n.same_as_run_id IS NULL
          AND (n.started_at, n.id) > (r.started_at, r.id)
          AND n.started_at < sqlc.arg(superseded_before)::timestamptz
      ))
    )
),
marked AS (
  UPDATE search_run SET releases_pruned_at = now()
  WHERE id IN (SELECT id FROM expired)
  RETURNING id
)
DELETE FROM search_run_release
WHERE run_id IN (SELECT id FROM marked);

-- name: MarkSearchRunsOrphanedByPrune :exec
-- Runs that read their releases from a run about to be deleted lose them:
-- mark them pruned before the delete clears their same_as_run_id. The
-- protected set matches PruneSearchRuns.
UPDATE search_run
SET releases_pruned_at = COALESCE(releases_pruned_at, now())
WHERE same_as_run_id IN (
  SELECT r.id FROM search_run r
  WHERE r.started_at < sqlc.arg(before)::timestamptz
    AND r.id NOT IN (
      SELECT unnest(ARRAY[l.id, COALESCE(l.same_as_run_id, l.id)])
      FROM want w
      CROSS JOIN LATERAL (
        SELECT sr.id, sr.same_as_run_id FROM search_run sr
        WHERE sr.want_id = w.id
        ORDER BY sr.started_at DESC, sr.id DESC
        LIMIT 1
      ) l
      WHERE w.status NOT IN ('available', 'failed', 'canceled')
    )
);

-- name: PruneSearchRuns :execrows
-- Delete runs that started before before, except an unfulfilled want's latest
-- run and the run holding its release rows: deleting the holder would cascade
-- to rows PruneSearchRunReleases keeps.
DELETE FROM search_run r
WHERE r.started_at < sqlc.arg(before)::timestamptz
  AND r.id NOT IN (
    SELECT unnest(ARRAY[l.id, COALESCE(l.same_as_run_id, l.id)])
    FROM want w
    CROSS JOIN LATERAL (
      SELECT sr.id, sr.same_as_run_id FROM search_run sr
      WHERE sr.want_id = w.id
      ORDER BY sr.started_at DESC, sr.id DESC
      LIMIT 1
    ) l
    WHERE w.status NOT IN ('available', 'failed', 'canceled')
  );

-- name: PruneIndexerSearchOutcomes :execrows
DELETE FROM indexer_search_outcome
WHERE searched_at < sqlc.arg(before)::timestamptz;
