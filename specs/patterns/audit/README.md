---
status: v1
---

# Activity — events, evidence, and the story of the library

Arrflix keeps a record of what happened, who or what made it happen, and why. A title has a story ("requested → searched 14 times → grabbed → imported → available"), a user has a history ("changed the 4K routing rule, via Claude"), and every automated choice can be explained after the fact. This doc defines how that record is shaped, who writes it, and how it is read.

> **Beyond what's built:** most producers and every read surface. The event store, the Principal and the write and list paths exist (`activity_event`, `internal/activity`, `internal/principal`, `ActivityService`), the session lifecycle is recorded as `session.*` events, every automatic search is recorded as a search run with `search.completed` events (read through `search-history-get` and `search-runs-get`), an operator asking for a want to be searched now is recorded as `search.requested`, a daily pruner enforces retention, and a batch of rule changes can be undone (`POST /api/v1/activity/batches/{batchId}/undo`); there is no Activity view, entity timeline or HTTP read operation. Today `match_decision`, `download_job_event` and `import_task_event` record per-entity history in their own shapes, and a request row keeps only its latest decision. V1 builds the event store, configuration-change events and session events (`REQ-ACT-*` in [V1.md](../../V1.md)), search history (`REQ-SEARCH-004`, `REQ-SEARCH-005`), and batches with [undo](#undo) (`REQ-MCP-008`). The read surfaces in the app follow in V1.1.

## TL;DR

- **One shared event store, many evidence tables.** Every story beat is one row in `activity_event`: when, what kind, who (or the system), through what, about which entities, a summary, and a pointer to its evidence. What explains an automated choice in depth (per-release rejections, match candidates) stays in the producer's own table.
- **Who acted is a field, not a stream.** A person's change, an agent's change and an automated decision are all events. The *action log* ("what did Kyle do?") is a filter over events, not a separate table.
- **Every event records `via`.** The credential that authenticated, the door it came through (web, API, MCP), and the client's self-reported name. "Kyle · via Claude (MCP)" is a first-class answer.
- **Events are about entities, plural.** A link table attaches each event to every entity it concerns. Any entity's timeline, and any user's page, is one indexed query.
- **Written with the change, in the same transaction.** No change without its event; no event for a change that rolled back. Services and workers write them, from the request's Principal.
- **Retention is per kind, and evidence expires before the story.** "Searched; 47 releases considered" outlives the 47 per-release rows.
- **Configuration changes carry before/after snapshots**, secrets redacted. That is what makes [undo](#undo) possible, and what makes agent-driven writes safe to allow.

## Vocabulary

| Term | Means |
| --- | --- |
| **Event** | One story beat, in `activity_event`. Small, uniform, browsable. |
| **Evidence** | A producer's own record that explains an automated choice in depth: a search run's per-release verdicts, a match's ranked candidates. Linked from its event. Optional — most events need none. |
| **Actor** | The user an event is attributed to, or the system. |
| **Via** | How the actor reached Arrflix: credential, door, client hint. |
| **Subject** | An entity an event is about. An event has one or more. |
| **Activity** | The read surfaces over events: the global feed, an entity's timeline, a user's page. |
| **Action log** | Activity filtered to events with a user as actor. A view, not a store. |

"Audit" is not used as a term: it was carrying three meanings (explaining automated choices, recording who did what, and hygiene's nightly check). Hygiene's job is a *check*, not an audit.

## Why one event store with separate evidence

Producers have genuinely different evidence. A search run's per-release gate trace, a match's supersession chain and a hygiene finding's lifecycle don't share a schema, and forcing them into one table either loses information or buries it in JSONB. That evidence stays with its producer.

The *story* is uniform, though. Every beat has a time, a kind, an actor, subjects and a sentence. Browsing it — newest first, paginated, filtered by entity, actor or kind, scoped by what the reader may see — needs one indexed table. Reading it as a union over every producer's table makes each new producer a change to the feed query, its pagination and its scoping.

So the split is by *granularity*, not by producer: events are the story, evidence is what you drill into.

## The event

The columns of `activity_event`:

| Field | Meaning |
| --- | --- |
| `id`, `occurred_at` | Identity and time of the beat. `occurred_at` defaults to `clock_timestamp()`, so events written in one transaction keep the order they were written in. |
| `kind` | Typed dotted name, owned by the producer: `search.completed`, `routing_rule.updated`, `request.approved`, `download.grabbed`, `session.created`. Determines renderer and retention. |
| `actor_user_id` | The user it is attributed to. NULL means the system, or an anonymous caller (told apart by `via_credential`). The FK is `ON DELETE SET NULL`. |
| `actor_label` | The actor's username, snapshotted at write time, so the story survives renaming or deleting the account. |
| `via_credential` | `none` / `session` / `system` today (`token` and `oauth` arrive with their doors), plus the credential's id and a **snapshot of its label** ("Claude", "Kyle's iPhone"), so renaming or revoking a token doesn't rewrite history. For a session the label is the device name exactly as stored, NULL when the user never named it; a renderer then falls back to the frontend's `deviceLabel(via_client)`, the same rule the Devices page uses. |
| `via_door` | `web` / `api` / `mcp` / `system`. |
| `via_client` | Self-reported client name and version (MCP `clientInfo`, user agent). Display only. |
| `summary` | A plain-text sentence, written at event time, with names as they were then. The fallback for any reader without a renderer for this kind, including agents. |
| `data` | Small JSONB the renderer needs: name snapshots, outcome, counts, and for configuration changes the before/after snapshot. Bounded; anything large is evidence. |
| `evidence_type`, `evidence_id` | Optional pointer to the producer's evidence row, for drill-down. Both or neither. The id is text, since evidence is keyed by UUID or bigint. |
| `batch_id` | The [batch](#undo) a configuration event belongs to: every configuration event one transaction records shares it, and a later write can join it. NULL on other events and on events from before batches existed. |
| `undoes_batch_id` | Set on the events an undo records: the batch it reversed. |

And, one-to-many:

| Field | Meaning |
| --- | --- |
| `subject_type`, `subject_id` | An entity the event is about: `media_item`, `want`, `request`, `user`, `routing_rule`, `library`, `downloader`, … The id is text: a UUID as text, a setting by its key, a singleton entity as `"all"`. There is no FK, so a deleted entity's history stays readable. |
| `role` | `primary` (exactly one — what the summary is about) or `related`. |

The event's `occurred_at` is copied onto each subject row, so the entity timeline query is one scan of the `(subject_type, subject_id, occurred_at DESC)` index.

### Actor and via are trustworthy in different degrees

The credential and the door are verified: they are what authenticated and where the request entered. They are the only parts of `via` that may affect authorization or be treated as fact. The client hint is whatever the client says it is; OAuth client names are self-declared too. Rendered as "Kyle · via Claude (MCP)" with the detail on hover.

### Rules are subjects, not actors

An automated choice made because a rule matched has the system as actor and the rule as a `related` subject. "This rule fired 47 times this week" is then the rule's timeline. A user who bulk-applies a rule is the actor; the rule is still a subject.

## What becomes an event

> An event is something a person would want to see when reading the story of a title, a user or a setting.

- **State changes a user would notice**: a request decided, a want grabbed or failed, an import completed, a file matched or re-matched.
- **Every change a person makes** to configuration, users, requests or the library, through any door.
- **Completed automated decisions**: a search run (with its outcome), a routing dispatch, a hygiene finding opened or resolved.
- **Security-relevant authentication**: session created, revoked, reuse detected; token created and revoked.

Not events: polling ticks, progress percentages, retries in flight, and transient upstream failures that recovered. Those are logs, or [connectivity health](../connectivity-health/README.md) when they're about an upstream. A failure becomes an event when it changes what a user sees ("import failed").

**Granularity:** one event per beat, not per item considered. A search run is one `search.completed` event; its 47 candidates are evidence.

## Writing events

- **Services and workers write events** with `ActivityService.Record(ctx, txRepo, event)`, inside the `InTx` that makes the change. Handlers don't (they don't know the diff or the subjects); domain modules don't (they're pure). An event type implements `activity.Event` and is listed in `activity.Registered`.
- **`Record` is the gate.** It fails with Internal, rolling the change back, when the context carries no principal, when the repository isn't the one `InTx` handed out, or when the subjects don't have exactly one primary. Producers check none of this themselves.
- **Actor and via come from the Principal** in the context (`internal/principal`). HTTP middleware puts an **anonymous** principal on every request (no user, credential `none`, door `web`) and upgrades it to a session principal once a bearer token validates; every access token names its session. Anonymous is not the system: the system is credential `system` through door `system`. Background roots in `cmd/api` run as `principal.System(component)`, which nothing else may call. A write with no principal at all is a bug, not a system event.
- **Secrets never enter an event.** Snapshots go through the same redaction as API responses: a downloader's password is recorded as changed, never as a value.
- **Events are append-only.** Corrections are new events. Only retention deletes.

## Retention

Each kind declares a retention class. Evidence has its own retention and typically expires first; an event whose evidence is gone still renders, with "details expired".

Defaults (a `System → Retention` page to configure them is unbuilt):

| Class | Examples | Default |
| --- | --- | --- |
| Actions by a person | configuration changes, request decisions, user management, token lifecycle | Forever |
| Milestones | grabbed, imported, available, matched, finding opened/resolved | 1 year |
| Routine automated outcomes | `search.completed` with nothing acceptable | 90 days |
| Authentication | session created / revoked | 1 year |

Search evidence is kept per run, not per verdict:

| Evidence | Default |
| --- | --- |
| A run's releases, once a later run of the want found something different | 30 days after that later run |
| The releases of a run that grabbed or proposed its pick | 90 days |
| The releases the latest run of an unfulfilled want reads | While the want isn't `available`, `failed` or `canceled` |
| Search runs | 90 days, except the latest run of an unfulfilled want, the run holding its releases, and a run that a kept run repeats (so pruning never turns a repeat into a change) |
| Indexer outcomes | 30 days |
| Match decisions | Forever (the supersession chain is the story) |
| Hygiene findings — dismissed | Forever (so they don't re-surface) |

A daily pruner (`internal/jobs/retention`, `RetentionService.Prune`, under `principal.System("retention")`) enforces the event classes and the search evidence, and logs counts. Event classes are resolved in code from `activity.Registered`; a kind not registered is never pruned. A run whose releases were pruned has `releases_pruned_at` set and reads as "releases expired". The periods are constants in code; the settings page is unbuilt.

## Reading

One list operation with filters, used by every surface and by MCP:

- **Subject** — an entity's timeline (title focus page, user page, rule, library, downloader).
- **Actor** — what a user did. A user page shows both: things they did (actor) and things done to them (subject).
- **Kind** prefix, **door**, **time range**, cursor pagination, newest first.

| Surface | Query |
| --- | --- |
| `/activity` | All events the reader may see. |
| Entity timeline | `subject = X`. A component every focus page can embed. |
| User page | `actor = U` ∪ `subject = U`. |
| Drill-down | Follows `evidence_ref` to the producer's own detail view. |

Activity is history; [title status](../../modules/title-status/README.md) is state. A title page renders its current state from the projection and its story from events. New events may be published over [realtime](../../modules/realtime/README.md) so open timelines grow live.

**Visibility.** Admins see every event. Requester visibility is a predicate over subjects (an event about their own request, want or tracking), defined in the [users spec](../../modules/users/README.md#activity-visibility-scoping). Scoping by subject is one more reason subjects are tabular.

## Producer contract

A producer:

1. Declares its event kinds, each with a retention class and a `summary` template.
2. Writes its events in the same transaction as the change, with subjects, and actor and via from the Principal.
3. Owns evidence tables if its decisions need explaining in depth, sets `evidence_ref`, and declares their retention.
4. Registers a frontend renderer per kind (icon, sentence, link), and a drill-down route if it has evidence.

## First producers

The event shape is designed against two producers at opposite ends — if it fits both, it fits the rest. Both ship in V1.

### Search history (automated, high volume, with evidence)

Owned by [acquisition](../../modules/acquisition/README.md#decision-logging); satisfies `REQ-SEARCH-004`, `REQ-SEARCH-005` and `REQ-SEARCH-006`. Built: `SearchHistoryService` writes it, `search-history-get` and `search-runs-get` read it (`jobs.read`).

- **Run:** every automatic search of a want is a `search_run`, keyed by the search's `search_id`, so its indexer outcomes (`indexer_search_outcome`) are its own. It holds the query, the outcome and counts. Outcomes:
  - `grabbed`: a release was picked and sent;
  - `proposed`: a release was picked and parked as a proposal for approval; nothing was sent;
  - `grab_failed`: a release was picked but couldn't be sent, e.g. no default library; `outcome_detail` holds the error;
  - `nothing_acceptable`, `nothing_found`, `indexers_unavailable`.
- **Evidence:** one `search_run_release` row per release considered (the same release on two indexers is two rows), with what the checks parsed, its verdict (`picked`, `runner_up`, `rejected`, `excluded`; the run's outcome says whether the pick was grabbed, proposed or failed to send), the stage that decided it (`relevance`, `exclusion`, `quality`), the gate and detail, and the score.
- **Collapsing repeats.** Every run gets a row, but a run whose fingerprint (outcome, indexer statuses, and every release's verdict and reason) equals the want's previous run stores no release rows: `same_as_run_id` points at the run that holds them, and no event is written. The want counts its searches (`search_count`, `first_searched_at`, `last_searched_at`); the counters outlive pruning. This answers open question 1 without making events mutable.
- **Event:** `search.completed`, Routine retention, written with the run when its result changed. `data` is `{outcome, resultCount, rejectedCount, excludedCount, runnerUpCount, indexers: {answered, empty, failed, unavailable}}`; the summary is a template with no title or release name ("Search found nothing acceptable among 47 releases", "Search proposed a release from 12 releases for approval"); evidence is `("search_run", id)`.
- **Subjects:** the want (primary), the media item, the quality profile and, for a season-scoped search, the sibling wants.
- **Written** inside the grab's transaction on the grab path, so there's no grab without its run, and in a transaction of its own otherwise, including when the search fails. A search whose pick itself fails (its quality profile can't be loaded) records no run: nothing was decided, and its indexer outcomes are still kept. The actor is the acquisition worker's system principal. The interactive candidate search records no runs.
- **Asking for a search:** an operator's `wants-search-now` records `search.requested` (Forever, an action by a person), in the request's transaction, with the want primary and its media item related, and the summary naming who asked ("admin asked for a search"). It is written for every accepted request, so a forced search that repeats the previous result, and records no `search.completed`, still shows that someone asked. A refused request records nothing.
- A grab also produces `download.grabbed`, with the routing rule that fired, the library and the downloader as related subjects (unbuilt).

### Configuration changes (human, low volume, with a diff)

Which entities are configuration, which of their fields are secret, and how they reference each other is defined once, in the [config manifest](../config-manifest/README.md). This producer covers every entity the manifest lists; nothing here keeps its own list.

- **Events:** `<entity>.created`, `.updated`, `.deleted` for each manifest entity, plus operations that change several at once (`routing_rules.reordered`).
- **Subjects:** the changed entity (primary), plus entities it references (a routing rule's target library).
- **Data:** the before and after snapshot of **that one entity** — one routing rule, one quality profile with its format scores — never the whole configuration. A few hundred bytes to a few KB. Secret fields are redacted per the manifest. Snapshots, not patches: the diff is computed when read, and a snapshot is what undo restores.
- No evidence table; the snapshot is the evidence.

**Snapshots.** Each kind has a snapshot function in `internal/configmanifest` (`SnapshotDownloader`, `SnapshotLibrary`, …) that builds the snapshot field by field, never by marshaling the `model.*` type: secrets are `json:"-"` on the models, so a plain marshal would drop them and redaction could never report one as changed. Each secret appears under the field name the manifest declares. A snapshot holds what the entity says: its settings, the entities it references by id, and its child rows in a stable order (a downloader's path mappings, sorted). It leaves out the entity's id (that is the subject), `createdAt`, `updatedAt`, a setting's `version`, and a routing rule's `position`.

**Subjects.** The entity is primary: its row id, a setting's key, or `all` for a singleton that covers a whole table. The entities it references are related. A reorder (`routing_rules.reordered`) has `routing_rule/all` as its primary subject; positions live only in that event, which is why a rule's snapshot leaves `position` out.

**Recording.** Every write runs in one transaction: read the before under a row lock, write, read the after, record. The before and after are compared **unredacted**, so a change to a secret alone is a change; an update that changes nothing records nothing. Only then are both snapshots redacted and stored. A write that fails or rolls back records nothing.

**Cause.** `data.cause: {kind, id}` marks a change to this entity made by a write to another entity, not only by a delete. Making a downloader the default records `downloader.updated` for the previous default, with the promoted downloader as its cause. The cause is also a related subject, so the change appears on the causing entity's timeline.

**Write paths.** Each kind records the writes it actually has. Downloaders and libraries: created, updated, deleted. The email provider and settings are saved by upsert: `.created` the first time, `.updated` after; neither has a delete. The VAPID config is generated once at startup: `.created` only. Quality profiles (with their format scores) and custom formats: created, updated, deleted; a profile's related subjects are every custom format it scores before or after the change. Routing rules and name templates: created, updated, deleted; a rule's related subjects are the downloader, library and name template it references before or after the change. Creating, deleting and reordering rules lock the rule table, since each depends on the whole list. A reorder records one `routing_rules.reordered` event on `routing_rule/all`, with `data: {before, after}`, each the ordered list of `{id, name}`, and every rule whose place in the order changed as a related subject; submitting the current order records nothing. Making a name template the default demotes the type's previous default, recorded with the promoted template as its cause, as for downloaders. A type's default name template can't be unset (Validation) or deleted (Conflict), so routing always has one to fall back to. The tier grid is one entity: binding a cell records `tier_bindings.updated` on `tier_bindings/all`, snapshotting the whole grid as `{"<tier>/<domain>": "<profile id>"}`, with the newly bound and the replaced profile as related subjects. Startup seeds (the VAPID config, the TMDB key from the environment, the quality presets with their custom formats and the initial tier grid, the default name templates) record under the principal startup runs with, `System("startup")`, and only for rows they actually insert.

**Cascades.** A foreign-key cascade is recorded from what the database did: the dependents are read and locked before the delete and re-read after it. Deleting a custom format records `quality_profile.updated` for every profile that scored it, with the score gone and the delete as its `cause`, then `custom_format.deleted`. Deleting a downloader, library or name template clears it from every routing rule that used it (`ON DELETE SET NULL`); each such rule records `routing_rule.updated` with the field now null and the delete as its `cause`, then the deleted entity records its own `.deleted`. Deleting a quality profile bound to a tier is refused with a Conflict instead of cascading the binding away, and records nothing.

**Guard.** An integration test (`TestReqAct001_EveryConfigKindRecordsItsWrites`) holds a table keyed by manifest kind, listing each kind's write operations; it runs each through the API and asserts it records its one event. It fails when a manifest kind has no entry (other than kinds declared as having no writer, today `size_defaults`), when an entry's verbs differ from the events `activity.Registered` declares for that kind, or when a registered event about configuration that isn't a `<kind>.<verb>` (the reorder) has no entry of its own. The cascades and default demotions have entries of their own too.

### Undo

**Batches.** Every configuration write gets a `batch_id`, through any door, and all the events the write records share it, cascades and default demotions included: `Repository.InTx` gives each transaction a fresh batch id, and `ActivityService.Record` stores it on configuration events (`ConfigChange` and `routing_rules.reordered`). Other events (sessions, tokens) have none. Through [MCP](../mcp/README.md#changing-the-rules), later writes can join an earlier batch (`ActivityService.InBatch`): only the credential that started it may add to it, not once it has been undone, and never to an undo's own batch. Joining and undoing both lock the batch first, so an undo sees all of a joined write or none of it. Events from before batches existed have none and can't be undone.

**What can be undone.** A batch whose events are all about rules: quality profiles, custom formats, tier bindings, routing rules and name templates. One that also touches a downloader, library or setting is refused, since a redacted secret can't be restored and those are facts about the server, not choices. A batch written by the system, such as the startup seeds, is refused too.

**How.** Undo (`UndoService`) works out each entity's net change across the batch, the first event's before and the last event's after, then restores the before, in one transaction and in an order that satisfies references: custom formats, quality profiles with their format scores, tier cells, name templates (first giving up every name and default the batch changed, since both are unique), routing rules, the rule order, and last the deletes of what the batch created. An entity created and deleted within the batch, or left as it began, needs nothing; a batch with no net change is refused.

- **An updated entity** gets its earlier snapshot back.
- **A created entity** is deleted.
- **A deleted entity** is recreated with its original id, so its timeline continues and references to it resolve.
- **A reorder** puts the earlier order back.

Each rule kind's snapshot has an inverse in `internal/configmanifest` (`RestoreRoutingRule`, …), and the quality, routing and name template services restore their own entities through the undo's transaction.

**It refuses instead of overwriting.** Each of these is a Conflict, and nothing is written:

- **An entity differs from the batch's after**, is missing, or exists when the batch deleted it. The detail names the entity and, from its latest event after the batch, what happened, who did it and when, up to three, then "and N more". If the batch was already undone, it says so instead. The tier grid is folded and compared cell by cell, so only the cells the batch changed count. Snapshots are compared after a JSON round trip, so a stored number equals a fresh one.
- **Something outside the batch now uses what the batch created**: a profile that scores the format, a rule that uses the template, a tier bound to the profile, a tracking on the profile. Deleting it would cascade into that entity unrecorded.
- **Something else changed an entity in the middle of the batch**, between two of its writes: one of the batch's events doesn't start where its previous one ended. Going back to the first before would lose that change, so it is refused in the same words.
- **The restored entity isn't valid any more.** It runs the checks a save runs, against the undo's transaction, so it sees entities restored a moment earlier. A rule whose library is gone, or whose "Save to" folder is missing, is refused with that reason.
- **The snapshot has different fields from today's.** It was recorded by another version of Arrflix, and a guess could lose a setting.

**Rule order.** A rule's snapshot leaves out its position, so `routing_rule.created` and `.deleted` also carry the rule's 0-based place in the list as `data.index`: after the create, before the delete. Updates don't carry it. Undo replays the batch's order changes backwards over the current list, newest first: an undone create takes the rule out, an undone delete puts it back at its index, or last if the list is now shorter, and an undone reorder needs the list to equal the reorder's `after` and makes it its `before`, or the undo is refused. Every index the undo records is the rule's true place at that moment, so the undo can itself be undone; it records `routing_rules.reordered` only when the batch contained a reorder.

**Undo is a change.** It writes ordinary events in a batch of its own, with `undoes_batch_id` naming the batch it reversed. History is never rewritten, and undoing the undo is how to redo.

**Operation.** One service method, `UndoService.UndoBatch`, behind `POST /api/v1/activity/batches/{batchId}/undo` (`activity-undo-batch`) and, with the MCP write tools, the `undo_changes` tool, under `admin.rules.write`. It returns the undo's own batch id, the batch it reversed, and each change it recorded.

Change history is not a backup. Retention can prune it, and rebuilding the whole configuration at a past moment would mean replaying every event. Export, import and whole-configuration versions are the manifest's concern.

## Existing tables

| Table | Becomes |
| --- | --- |
| `match_decision` | Evidence. Each decision also writes a `match.decided` event. `decided_by` is a nullable FK to `app_user` with `ON DELETE SET NULL`, plus a `decision_auto` flag (as on `request`), so the matcher's own views keep working after the actor is deleted. |
| `download_job_event`, `import_task_event` | Evidence: the per-job operational log, unchanged. Milestones (grabbed, completed, failed, imported) write events, and so does a person's action on a job (requesting a reimport), with its actor. Deleting a job cascades its log away; the events survive and render "details expired". |
| `auth_audit` | Dropped (migration `0044`), replaced by the `session.*` kinds: `session.created`, `session.refreshed`, `session.revoked`, `session.reuse_detected`, with the user as primary subject and, except for reuse detection, as actor ([users](../../modules/users/README.md#admin-action-audit)). Admin actions become events with an actor and a user subject. Only state lives in `user_session`; its history is events. |
| Request `decided_by` / `decided_at` | Stay as current state. Each transition also writes a `request.*` event, which is the history the [requests spec](../../modules/requests/README.md#audit) asks for. |

Evidence tables need no pointer back to their event; the event's `evidence_ref` carries the link. `match_decision` is keyed by `BIGSERIAL` and the rest by UUID, so `evidence_ref` holds an id of either form.

Existing rows are not backfilled into events; timelines start when their producer starts writing.

## What this does not do

- **Compliance-grade audit.** Rows are not signed or tamper-evident.
- **Replace logs.** Operational and runtime detail stays in logs.
- **Replace per-subsystem workspaces.** The matcher inbox, the hygiene dashboard and the request queue stay; Activity links into them.
- **Restore the whole configuration.** Undo reverses one batch of rule changes. Going back to a past moment is the [config manifest](../config-manifest/README.md)'s concern.

## Open questions

1. **Coalescing repeats. (Answered: a repeat is counted on the want and stored as a run without releases or an event, see [Search history](#search-history-automated-high-volume-with-evidence). Events stay append-only.)**
2. **Grouping for undo. (Answered: `batch_id`, see [Undo](#undo).)**
3. **Permission to read. (Answered: `activity.read`, granted to admins.)**
4. **Directory name.** This doc lives at `patterns/audit/`, linked from many specs. Rename to `patterns/activity/` and update links?
5. **Hygiene for configuration.** Contradictory or never-matching rules are configuration entropy. A hygiene category, or something else? Raised here because the evidence would be events; owned by [hygiene](../../modules/hygiene/README.md).

## Neighbors

- [Acquisition](../../modules/acquisition/README.md) — search history producer
- [Matching](../../modules/matching/README.md) — `match_decision` evidence
- [Requests](../../modules/requests/README.md) — request lifecycle events
- [Users](../../modules/users/README.md) — actors, session events, visibility scoping
- [Hygiene](../../modules/hygiene/README.md) — findings as events and evidence
- [Title status](../../modules/title-status/README.md) — state, where this is history
- [Config manifest](../config-manifest/README.md) — which entities config-change events cover, and which fields are secret
- [Facts and decisions](../facts-and-decisions/README.md) — configuration that config-change events record
- [Errors](../errors/README.md) — sibling cross-cutting pattern
