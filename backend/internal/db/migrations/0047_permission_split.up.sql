-- Finer permission keys, so a token preset can say "read everything, change
-- only the rules" (internal/authz).
--
--   admin.rules.read/.write      quality, custom formats, tiers, routing and
--                                name templates (from admin.settings.*)
--   admin.downloaders.read       downloader reads and the saved path check
--                                (from admin.downloaders.manage)
--   admin.indexers.read          indexer reads (from admin.indexers.manage)
--   activity.read                the activity history
--
-- Every existing grant on a source key is copied to its new key with the same
-- subject, scope and effect. Copying deny grants keeps a user-level deny
-- holding after the split, so no role's or user's access changes.

INSERT INTO permission (key, description) VALUES
  ('admin.rules.read', 'View quality, routing and naming rules, and test them'),
  ('admin.rules.write', 'Change quality, routing and naming rules'),
  ('admin.downloaders.read', 'View downloaders and check their paths'),
  ('admin.indexers.read', 'View indexers'),
  ('activity.read', 'View the activity history')
ON CONFLICT (key) DO NOTHING;

UPDATE permission SET description = 'View general settings and the email provider'
WHERE key = 'admin.settings.read';
UPDATE permission SET description = 'Change general settings and the email provider'
WHERE key = 'admin.settings.write';

INSERT INTO permission_grant (subject_type, subject_id, permission_key, resource_type, resource_id, effect)
SELECT g.subject_type, g.subject_id, m.new_key, g.resource_type, g.resource_id, g.effect
FROM permission_grant g
JOIN (VALUES
  ('admin.settings.read', 'admin.rules.read'),
  ('admin.settings.write', 'admin.rules.write'),
  ('admin.downloaders.manage', 'admin.downloaders.read'),
  ('admin.indexers.manage', 'admin.indexers.read')
) AS m (old_key, new_key) ON g.permission_key = m.old_key
ON CONFLICT DO NOTHING;

INSERT INTO permission_grant (subject_type, subject_id, permission_key, effect)
SELECT 'role', r.id, 'activity.read', 'allow' FROM role r
WHERE r.name = 'admin'
ON CONFLICT DO NOTHING;

ALTER TABLE api_token DROP CONSTRAINT IF EXISTS api_token_preset_check;
ALTER TABLE api_token ADD CONSTRAINT api_token_preset_check
  CHECK (preset IN ('read_only', 'rules', 'full'));
