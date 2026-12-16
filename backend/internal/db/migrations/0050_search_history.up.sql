-- search_run is one automatic search of a want: what was asked, how it ended,
-- and how many releases it saw. Its id is the search_id its
-- indexer_search_outcome rows share. Design: specs/patterns/audit/README.md
-- (First producers → Search history).
--
-- outcome:
--   grabbed              a release was picked and sent
--   proposed             a release was picked and parked for approval
--   grab_failed          a release was picked but couldn't be sent;
--                        outcome_detail holds why
--   nothing_acceptable   releases came back, none was picked
--   nothing_found        no releases came back
--   indexers_unavailable no indexer answered
--
-- fingerprint is a hash of the outcome, the indexer statuses and every
-- release's verdict. A run whose fingerprint equals the want's previous run
-- stores no release rows; same_as_run_id points at the run holding them.
-- releases_pruned_at is set when retention deletes a run's release rows.
CREATE TABLE IF NOT EXISTS search_run (
  id                 UUID PRIMARY KEY,
  want_id            UUID NOT NULL REFERENCES want(id) ON DELETE CASCADE,
  media_item_id      UUID NOT NULL REFERENCES media_item(id) ON DELETE CASCADE,
  quality_profile_id UUID REFERENCES quality_profile(id) ON DELETE SET NULL,
  started_at         TIMESTAMPTZ NOT NULL,
  finished_at        TIMESTAMPTZ NOT NULL,
  query              JSONB NOT NULL,
  outcome            TEXT NOT NULL CHECK (outcome IN
                       ('grabbed', 'proposed', 'grab_failed', 'nothing_acceptable', 'nothing_found', 'indexers_unavailable')),
  outcome_detail     TEXT,
  result_count       INT NOT NULL,
  runner_up_count    INT NOT NULL,
  rejected_count     INT NOT NULL,
  excluded_count     INT NOT NULL,
  fingerprint        BYTEA NOT NULL,
  same_as_run_id     UUID REFERENCES search_run(id) ON DELETE SET NULL,
  releases_pruned_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_search_run_want ON search_run (want_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_search_run_started ON search_run (started_at);
CREATE INDEX IF NOT EXISTS idx_search_run_same_as ON search_run (same_as_run_id) WHERE same_as_run_id IS NOT NULL;

-- search_run_release is one release a run considered, with what the checks
-- saw and their verdict. The same release on two indexers is two rows.
--
-- verdict: picked (the search's choice, whether it was then grabbed, proposed
-- or failed to send), runner_up (passed, not picked), rejected (failed
-- relevance or quality), excluded (blocklisted for the want).
-- stage is the check that decided a rejected or excluded release; NULL for
-- picked and runner_up. gate and detail are that check's reason.
-- parsed holds the parsed attributes: resolution, source, codec, release
-- group, bin, and the season and episodes a release covers.
CREATE TABLE IF NOT EXISTS search_run_release (
  id           UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  run_id       UUID NOT NULL REFERENCES search_run(id) ON DELETE CASCADE,
  indexer_id   BIGINT NOT NULL,
  indexer_name TEXT NOT NULL,
  guid         TEXT NOT NULL,
  title        TEXT NOT NULL,
  size         BIGINT NOT NULL,
  protocol     TEXT NOT NULL,
  grouping     TEXT NOT NULL CHECK (grouping IN ('single', 'pack')),
  parsed       JSONB NOT NULL,
  verdict      TEXT NOT NULL CHECK (verdict IN ('picked', 'runner_up', 'rejected', 'excluded')),
  stage        TEXT CHECK (stage IN ('relevance', 'exclusion', 'quality')),
  gate         TEXT,
  detail       TEXT,
  score        INT
);

CREATE INDEX IF NOT EXISTS idx_search_run_release_run ON search_run_release (run_id);

-- A want's cumulative search effort. Unlike attempt_count, which resets when
-- an indexer is reached, these only grow, and outlive search_run pruning.
ALTER TABLE want ADD COLUMN IF NOT EXISTS search_count INT NOT NULL DEFAULT 0;
ALTER TABLE want ADD COLUMN IF NOT EXISTS first_searched_at TIMESTAMPTZ;
ALTER TABLE want ADD COLUMN IF NOT EXISTS last_searched_at TIMESTAMPTZ;
