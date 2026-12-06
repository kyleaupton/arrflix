-- The role catalog is the two roles V1 offers: requester and admin
-- (REQ-ROLE-001). co_admin and viewer are deleted with their grants.
-- permission_grant.subject_id has no foreign key to role, so role-subject grants
-- are removed explicitly; user_role rows cascade from the role delete.
DELETE FROM permission_grant
WHERE subject_type = 'role'
  AND subject_id IN (SELECT id FROM role WHERE name IN ('co_admin', 'viewer'));

DELETE FROM user_role
WHERE role_id IN (SELECT id FROM role WHERE name IN ('co_admin', 'viewer'));

DELETE FROM role WHERE name IN ('co_admin', 'viewer');
