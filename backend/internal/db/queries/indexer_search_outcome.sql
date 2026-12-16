-- indexer_search_outcome: how each indexer answered one search. See migration 0048.

-- InsertIndexerSearchOutcomes writes every indexer's outcome for one search in
-- one statement. The per-indexer columns arrive as parallel arrays of equal
-- length, zipped by the select-list unnests; an empty error string is stored
-- as NULL.
-- name: InsertIndexerSearchOutcomes :exec
INSERT INTO indexer_search_outcome (
  search_id, searched_at, source, want_id,
  indexer_id, indexer_name, status, result_count, duration_ms, error
)
SELECT
  sqlc.arg(search_id)::uuid,
  sqlc.arg(searched_at)::timestamptz,
  sqlc.arg(source)::text,
  sqlc.narg(want_id)::uuid,
  o.indexer_id, o.indexer_name, o.status, o.result_count, o.duration_ms,
  NULLIF(o.error, '')
FROM (
  SELECT
    unnest(sqlc.arg(indexer_ids)::bigint[]) AS indexer_id,
    unnest(sqlc.arg(indexer_names)::text[]) AS indexer_name,
    unnest(sqlc.arg(statuses)::text[]) AS status,
    unnest(sqlc.arg(result_counts)::int[]) AS result_count,
    unnest(sqlc.arg(durations_ms)::int[]) AS duration_ms,
    unnest(sqlc.arg(errors)::text[]) AS error
) AS o;

