-- batch_id groups the configuration events one write recorded: every event a
-- transaction records about configuration shares it, cascades included. It is
-- what undo reverses as one change. Events from before batches existed, and
-- events that aren't about configuration, have none.
--
-- undoes_batch_id is set on the events an undo records, naming the batch it
-- reversed. Neither column has a foreign key: a batch is not a row.
ALTER TABLE activity_event ADD COLUMN IF NOT EXISTS batch_id UUID;
ALTER TABLE activity_event ADD COLUMN IF NOT EXISTS undoes_batch_id UUID;

CREATE INDEX IF NOT EXISTS idx_activity_event_batch
  ON activity_event (batch_id) WHERE batch_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_activity_event_undoes_batch
  ON activity_event (undoes_batch_id) WHERE undoes_batch_id IS NOT NULL;
