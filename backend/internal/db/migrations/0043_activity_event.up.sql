-- activity_event is the shared store of story beats: when something happened,
-- what kind of thing it was, who did it (NULL actor = the system) and through
-- what (via_*). Rows are append-only; no update query exists. Design:
-- specs/patterns/audit/README.md.
--
-- occurred_at defaults to clock_timestamp(), not now(), so several events
-- written in one transaction keep the order they were written in.
--
-- actor_label and via_credential_label are snapshots taken at write time (the
-- user's username, the session's label as stored), so renaming or deleting the
-- actor or the device doesn't rewrite history. via_credential_id has no FK
-- because sessions are swept.
CREATE TABLE IF NOT EXISTS activity_event (
  id                   UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
  occurred_at          TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(),
  kind                 TEXT NOT NULL,
  actor_user_id        UUID REFERENCES app_user(id) ON DELETE SET NULL,
  actor_label          TEXT,
  via_credential       TEXT NOT NULL CHECK (via_credential IN ('none','session','system')),
  via_credential_id    UUID,
  via_credential_label TEXT,
  via_door             TEXT NOT NULL CHECK (via_door IN ('web','api','mcp','system')),
  via_client           TEXT,
  summary              TEXT NOT NULL,
  data                 JSONB NOT NULL DEFAULT '{}',
  evidence_type        TEXT,
  evidence_id          TEXT,
  CHECK ((evidence_type IS NULL) = (evidence_id IS NULL))
);

CREATE INDEX IF NOT EXISTS idx_activity_event_actor
  ON activity_event (actor_user_id, occurred_at DESC, id DESC)
  WHERE actor_user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_activity_event_occurred
  ON activity_event (occurred_at DESC, id DESC);

-- activity_event_subject links an event to every entity it concerns: exactly
-- one 'primary' (what the summary is about) and any number of 'related'.
-- subject_id is text (a UUID as text, a setting by its key, a singleton as
-- 'all') and has no FK, so a deleted entity's history stays readable.
-- occurred_at is copied from the event so an entity's timeline is one index
-- scan.
CREATE TABLE IF NOT EXISTS activity_event_subject (
  event_id     UUID NOT NULL REFERENCES activity_event(id) ON DELETE CASCADE,
  subject_type TEXT NOT NULL,
  subject_id   TEXT NOT NULL,
  role         TEXT NOT NULL CHECK (role IN ('primary','related')),
  occurred_at  TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (event_id, subject_type, subject_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_activity_event_subject_primary
  ON activity_event_subject (event_id) WHERE role = 'primary';
CREATE INDEX IF NOT EXISTS idx_activity_event_subject_timeline
  ON activity_event_subject (subject_type, subject_id, occurred_at DESC, event_id DESC);
