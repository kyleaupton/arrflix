-- notification_episode_pending holds back-catalogue episodes that have become
-- available but not yet been announced. Rows sharing (recipient, tracking,
-- season) form one group; the group is announced as a single notification once
-- its newest row is 15 minutes old, and its rows are deleted in the same
-- transaction. An episode arriving after that starts a new group. Storing the
-- group (rather than holding it in memory) lets it survive a restart.
CREATE TABLE IF NOT EXISTS notification_episode_pending (
  recipient_user_id UUID NOT NULL REFERENCES app_user(id) ON DELETE CASCADE,
  tracking_id UUID NOT NULL REFERENCES tracking(id) ON DELETE CASCADE,
  season_number INT NOT NULL,
  episode_id UUID NOT NULL REFERENCES media_episode(id) ON DELETE CASCADE,
  added_at TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (recipient_user_id, episode_id)
);

CREATE INDEX IF NOT EXISTS idx_notification_episode_pending_group
  ON notification_episode_pending (recipient_user_id, tracking_id, season_number);
