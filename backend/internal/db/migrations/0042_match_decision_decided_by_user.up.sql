-- match_decision records who decided the way request does: decided_by is a
-- nullable reference to the user who made a manual decision, and
-- decision_auto is true when the matcher decided on its own. Deleting a user
-- keeps their decisions with decided_by NULL; decision_auto still says the
-- decision was manual.
--
-- Existing text values convert as: 'user:<id>' → (<id> if that user still
-- exists, else NULL; decision_auto false); anything else ('auto') → (NULL,
-- true). The id is compared as text so a malformed value can't fail the cast.
ALTER TABLE match_decision
  ADD COLUMN decision_auto BOOLEAN,
  ADD COLUMN decided_by_user UUID REFERENCES app_user(id) ON DELETE SET NULL;

UPDATE match_decision
SET decision_auto = decided_by NOT LIKE 'user:%',
    decided_by_user = (
      SELECT u.id FROM app_user u
      WHERE decided_by LIKE 'user:%'
        AND u.id::text = lower(substring(decided_by FROM 6))
    );

ALTER TABLE match_decision
  ALTER COLUMN decision_auto SET NOT NULL,
  DROP COLUMN decided_by;

ALTER TABLE match_decision RENAME COLUMN decided_by_user TO decided_by;
