-- Session lifecycle is recorded as session.* events in activity_event.
-- Existing auth_audit rows are not copied.
DROP TABLE IF EXISTS auth_audit;
