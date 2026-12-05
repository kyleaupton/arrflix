-- Notifications: the outbox (durable delivery record + bell-icon history) and the
-- per-user preference toggles. See specs/modules/notifications/README.md.

-- EnqueueOutbox writes one delivery row. status/attempts/timestamps take their
-- column defaults (queued, 0, now()); the delivery worker owns every later
-- transition. A row targets either a known user (recipient_user_id) or a literal
-- address (recipient_email, for transactional email to someone with no account);
-- transactional marks a row that bypasses preference-gating and never parks as
-- awaiting_config. dedup collision handling (ON CONFLICT) arrives with the typed
-- constructors that own the drop-vs-replace policy.
-- name: EnqueueOutbox :one
INSERT INTO notification_outbox (
  event_type, audience, recipient_user_id, recipient_email, channel, payload, dedup_key, transactional
)
VALUES (
  sqlc.arg(event_type),
  sqlc.arg(audience),
  sqlc.narg(recipient_user_id),
  sqlc.narg(recipient_email),
  sqlc.arg(channel),
  sqlc.arg(payload),
  sqlc.narg(dedup_key),
  sqlc.arg(transactional)
)
RETURNING *;

-- ListDueOutbox claims a batch of deliverable rows for the worker: queued and past
-- their backoff, oldest first. FOR UPDATE SKIP LOCKED lets worker goroutines drain
-- without contending; the caller marks each row delivering in the same transaction.
-- name: ListDueOutbox :many
SELECT * FROM notification_outbox
WHERE status = 'queued' AND next_attempt_at <= now()
ORDER BY created_at
LIMIT sqlc.arg(batch_size)
FOR UPDATE SKIP LOCKED;

-- MarkOutboxDelivering is the worker's claim: it flips a queued row to
-- delivering, guarded by status so the transition is a compare-and-set. A row
-- another worker already claimed (status no longer 'queued') matches nothing and
-- returns no row, which the repo surfaces as NotFound — the caller skips it.
-- claimed_at stamps the claim so ReclaimStaleDelivering can spot the row if this
-- worker dies before settling it.
-- name: MarkOutboxDelivering :one
UPDATE notification_outbox
SET status = 'delivering',
    claimed_at = now()
WHERE id = sqlc.arg(id) AND status = 'queued'
RETURNING *;

-- ReclaimStaleDelivering returns rows wedged in 'delivering' past the cutoff to
-- the queue — the self-heal for a crash between MarkOutboxDelivering's claim and
-- a terminal transition. Without it such a row is stranded for good: ListDueOutbox
-- selects only 'queued', so nothing ever looks at it again.
--
-- attempts is incremented rather than left alone (where the want reaper resets
-- free). The row *was* handed to an adapter and the delivery may have completed
-- before the crash — an SMTP relay that accepted the message, a push service that
-- returned 201 — so a reclaim is an honest at-least-once retry. It also keeps a
-- row that wedges the worker on every pass from cycling forever: attempts climbs
-- until the worker's retry budget kills it.
--
-- The cutoff is passed from Go for testability.
-- name: ReclaimStaleDelivering :many
UPDATE notification_outbox
SET status = 'queued',
    attempts = attempts + 1,
    next_attempt_at = now(),
    last_error = sqlc.arg(last_error),
    claimed_at = NULL
WHERE status = 'delivering'
  AND claimed_at < sqlc.arg(stale_before)
RETURNING *;

-- MarkOutboxDelivered settles a claimed row as delivered. Guarded by
-- status='delivering' so a row superseded mid-delivery stays superseded; such a
-- row matches nothing and surfaces as NotFound.
-- name: MarkOutboxDelivered :one
UPDATE notification_outbox
SET status = 'delivered', delivered_at = now()
WHERE id = sqlc.arg(id) AND status = 'delivering'
RETURNING *;

-- MarkOutboxAwaitingConfig parks a queued row whose channel adapter isn't
-- configured yet (email without SMTP). Guarded by status='queued' so the
-- transition is a compare-and-set mirroring MarkOutboxDelivering: a row another
-- worker already moved matches nothing and surfaces as NotFound. ListDueOutbox
-- filters status='queued', so a parked row naturally waits until RequeueAwaitingConfig
-- returns it to the queue.
-- name: MarkOutboxAwaitingConfig :one
UPDATE notification_outbox
SET status = 'awaiting_config'
WHERE id = sqlc.arg(id) AND status = 'queued'
RETURNING *;

-- RequeueAwaitingConfig drains parked rows back to the queue once a channel
-- becomes configured — called best-effort after an email provider is saved
-- enabled. Scoped to rows parked since @since (a bounded recent window) so a
-- save doesn't resurrect ancient parked mail. next_attempt_at resets to now so
-- the next drain picks them up immediately. Returns the number requeued.
-- name: RequeueAwaitingConfig :execrows
UPDATE notification_outbox
SET status = 'queued', next_attempt_at = now()
WHERE status = 'awaiting_config' AND created_at >= sqlc.arg(since);

-- RescheduleOutbox returns a transiently-failed row to the queue with an
-- incremented attempt count and a future next_attempt_at (the worker computes the
-- backoff). last_error keeps the most recent failure reason for history/debugging.
-- Guarded by status='delivering' so a row superseded mid-delivery can't return
-- to the queue; such a row matches nothing and surfaces as NotFound.
-- name: RescheduleOutbox :one
UPDATE notification_outbox
SET status = 'queued',
    attempts = attempts + 1,
    next_attempt_at = sqlc.arg(next_attempt_at),
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND status = 'delivering'
RETURNING *;

-- MarkOutboxDead settles a row as dead. Guarded by status IN ('queued',
-- 'delivering'): the worker kills both claimed rows and unclaimed queued rows
-- (no adapter for the channel). A row superseded mid-delivery matches nothing
-- and surfaces as NotFound, so it stays superseded.
-- name: MarkOutboxDead :one
UPDATE notification_outbox
SET status = 'dead',
    attempts = attempts + 1,
    last_error = sqlc.arg(last_error)
WHERE id = sqlc.arg(id) AND status IN ('queued', 'delivering')
RETURNING *;

-- name: GetOutbox :one
SELECT * FROM notification_outbox WHERE id = sqlc.arg(id);

-- ListInbox is the bell-icon read: a user's delivered in_app notifications, newest
-- first. Delivered-only — queued/failed rows aren't user-visible.
-- name: ListInbox :many
SELECT * FROM notification_outbox
WHERE recipient_user_id = sqlc.arg(user_id)
  AND channel = 'in_app'
  AND status = 'delivered'
ORDER BY created_at DESC
LIMIT sqlc.arg(row_limit);

-- CountUnreadInbox is the bell badge. A resolved row is no longer asking for
-- attention, so it doesn't count even if the user never opened it.
-- name: CountUnreadInbox :one
SELECT count(*) FROM notification_outbox
WHERE recipient_user_id = sqlc.arg(user_id)
  AND channel = 'in_app'
  AND status = 'delivered'
  AND read_at IS NULL
  AND resolved_at IS NULL;

-- ResolveInAppByDedupKey stamps every recipient's in_app row for one resolvable
-- notification as resolved, whatever the row's delivery status, so a row
-- delivered later still lands resolved. A row already resolved keeps its first
-- resolved_at. Returns the number of rows resolved.
-- name: ResolveInAppByDedupKey :execrows
UPDATE notification_outbox
SET resolved_at = now()
WHERE dedup_key = sqlc.arg(dedup_key)
  AND channel = 'in_app'
  AND resolved_at IS NULL;

-- SupersedeUndeliveredByDedupKey cancels the outbound (push/email) rows of a
-- resolvable notification that haven't gone out yet — queued (fresh or awaiting
-- a retry), parked awaiting_config, or claimed mid-delivery — so no one is
-- alerted about a condition that already cleared. The worker's settling
-- transitions (MarkOutboxDelivered, RescheduleOutbox, MarkOutboxDead) skip
-- superseded rows, so a row superseded mid-delivery is never requeued, marked
-- delivered or marked dead; the one attempt already in flight may still reach the
-- device. Returns the number of rows superseded.
-- name: SupersedeUndeliveredByDedupKey :execrows
UPDATE notification_outbox
SET status = 'superseded'
WHERE dedup_key = sqlc.arg(dedup_key)
  AND channel <> 'in_app'
  AND status IN ('queued', 'failed', 'awaiting_config', 'delivering');

-- MarkInboxRead marks one entry read, guarded by recipient so a user only touches
-- their own rows. Idempotent — re-marking a read row is a no-op.
-- name: MarkInboxRead :exec
UPDATE notification_outbox
SET read_at = now()
WHERE id = sqlc.arg(id)
  AND recipient_user_id = sqlc.arg(user_id)
  AND channel = 'in_app'
  AND read_at IS NULL;

-- name: MarkAllInboxRead :exec
UPDATE notification_outbox
SET read_at = now()
WHERE recipient_user_id = sqlc.arg(user_id)
  AND channel = 'in_app'
  AND status = 'delivered'
  AND read_at IS NULL;

-- Preference writes are one column at a time: the caller toggles exactly one of a
-- bundle's flags (subscribed / email / push), and the other columns must keep their
-- value (or stay NULL = "defer to the registry default"). Each query inserts the row
-- with just its column set — the rest default to NULL — and on conflict updates only
-- that column, so a push toggle never freezes the email default and vice versa. This
-- is what makes the lazy model lazy: an untouched flag stays NULL and keeps tracking
-- the in-code default.

-- name: SetBundleSubscribed :one
INSERT INTO notification_preference (user_id, bundle, subscribed)
VALUES (sqlc.arg(user_id), sqlc.arg(bundle), sqlc.arg(subscribed))
ON CONFLICT (user_id, bundle)
DO UPDATE SET subscribed = EXCLUDED.subscribed, updated_at = now()
RETURNING *;

-- name: SetBundleEmail :one
INSERT INTO notification_preference (user_id, bundle, email)
VALUES (sqlc.arg(user_id), sqlc.arg(bundle), sqlc.arg(email))
ON CONFLICT (user_id, bundle)
DO UPDATE SET email = EXCLUDED.email, updated_at = now()
RETURNING *;

-- name: SetBundlePush :one
INSERT INTO notification_preference (user_id, bundle, push)
VALUES (sqlc.arg(user_id), sqlc.arg(bundle), sqlc.arg(push))
ON CONFLICT (user_id, bundle)
DO UPDATE SET push = EXCLUDED.push, updated_at = now()
RETURNING *;

-- name: ListPreferences :many
SELECT * FROM notification_preference
WHERE user_id = sqlc.arg(user_id);

-- AddPendingEpisode files a back-catalogue episode into its recipient's pending
-- group for (tracking, season). added_at comes from the caller's clock; a repeat
-- for the same episode refreshes it rather than duplicating the row.
-- name: AddPendingEpisode :exec
INSERT INTO notification_episode_pending (
  recipient_user_id, tracking_id, season_number, episode_id, added_at
)
VALUES (
  sqlc.arg(recipient_user_id),
  sqlc.arg(tracking_id),
  sqlc.arg(season_number),
  sqlc.arg(episode_id),
  sqlc.arg(added_at)
)
ON CONFLICT (recipient_user_id, episode_id)
DO UPDATE SET tracking_id = EXCLUDED.tracking_id,
              season_number = EXCLUDED.season_number,
              added_at = EXCLUDED.added_at;

-- ListDuePendingEpisodeGroups returns every pending group whose newest episode
-- was added at or before the cutoff: nothing has joined it for the whole quiet
-- window, so it is ready to announce.
-- name: ListDuePendingEpisodeGroups :many
SELECT recipient_user_id, tracking_id, season_number
FROM notification_episode_pending
GROUP BY recipient_user_id, tracking_id, season_number
HAVING max(added_at) <= sqlc.arg(cutoff)::timestamptz;

-- TakePendingEpisodeGroup deletes one group's rows and returns their episode
-- ids, but only while the group is still due (no row newer than the cutoff). A
-- group an episode joined since it was listed, or one another flusher already
-- took, returns no rows.
-- name: TakePendingEpisodeGroup :many
DELETE FROM notification_episode_pending p
WHERE p.recipient_user_id = sqlc.arg(recipient_user_id)
  AND p.tracking_id = sqlc.arg(tracking_id)
  AND p.season_number = sqlc.arg(season_number)
  AND NOT EXISTS (
    SELECT 1 FROM notification_episode_pending n
    WHERE n.recipient_user_id = p.recipient_user_id
      AND n.tracking_id = p.tracking_id
      AND n.season_number = p.season_number
      AND n.added_at > sqlc.arg(cutoff)::timestamptz
  )
RETURNING p.episode_id;
