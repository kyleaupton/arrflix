-- indexer_search_outcome records how each indexer answered one search: one row
-- per indexer per IndexerSource.Search call. search_id is shared by every row
-- of that call; search history uses it as its run id. Rows are kept for
-- indexer health and stats, and pruned with search history.
--
-- status:
--   answered    returned one or more valid results
--   empty       answered with nothing
--   failed      errored, timed out, or Prowlarr recorded a failure for it
--   unavailable paused by Prowlarr after earlier failures, so not searched
--
-- indexer_id is Prowlarr's id, with no FK (like download_job.indexer_id);
-- indexer_name is its name at the time. error is the upstream message and is
-- untrusted text.
CREATE TABLE IF NOT EXISTS indexer_search_outcome (
  id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  search_id    UUID NOT NULL,
  searched_at  TIMESTAMPTZ NOT NULL,
  source       TEXT NOT NULL CHECK (source IN ('acquisition', 'interactive')),
  want_id      UUID REFERENCES want(id) ON DELETE SET NULL,
  indexer_id   BIGINT NOT NULL,
  indexer_name TEXT NOT NULL,
  status       TEXT NOT NULL CHECK (status IN ('answered', 'empty', 'failed', 'unavailable')),
  result_count INT NOT NULL,
  duration_ms  INT NOT NULL,
  error        TEXT
);

CREATE INDEX IF NOT EXISTS idx_indexer_search_outcome_search ON indexer_search_outcome (search_id);
CREATE INDEX IF NOT EXISTS idx_indexer_search_outcome_indexer ON indexer_search_outcome (indexer_id, searched_at DESC);
