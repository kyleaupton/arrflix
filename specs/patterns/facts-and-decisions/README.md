---
status: as-built
---

# Facts and decisions — where configuration lives

Arrflix asks for as little configuration as it can. Every setting is either a **fact** about the environment or a **decision** about what Arrflix should do, and the two live in different places. This doc is the test a new setting is held to before it gets a field, a form or a page.

> **Beyond what's built:** routing's downloader, library and name-template defaults are configured outside the rules, and the catch-all rule that replaces them is unbuilt. Every grab carries a fixed `arrflix` category, and a cancelled torrent gets a fixed `arrflix-canceled` tag. Path mappings are stored as volumes, not on each connection. Outcome simulation exists only as routing's dry-run.

## TL;DR

- **A fact is how the environment is**: a URL, credentials, where a downloader's folder appears on Arrflix's side. It lives on the entity it describes. Arrflix detects it when it can and asks only when it can't.
- **A decision is what Arrflix should do**: which downloader, which category, which folder, which release. It is always a rule — an action on a consumer of the [rules substrate](../rules/README.md). It is never a field on a downloader, library or user form.
- **Nothing configured still works.** An optional decision with no rule is simply not made: Arrflix sends nothing and the external system's own behaviour applies. A required decision gets its answer from a catch-all rule that setup creates.
- **Rules are judged by their outcome.** The UI shows what a rule set does to an example grab, not only the conditions in it.
- **Assisted setup uses the same operations as the UI.** An in-app assistant or an MCP client writes facts and rules through the same typed, save-validated operations. Nothing is configurable only through the assistant.
- **Arrflix's bookkeeping stays in Arrflix.** Arrflix tracks external items by their own id or hash and writes nothing of its own into external systems unless a rule asks for it.

## The test

> If two grabs at the same moment could reasonably want different values, it's a decision. Otherwise it's a fact.

One downloader has one URL whatever is being grabbed: a fact. A 4K movie and a TV episode can reasonably want different categories: a decision. Where a downloader's `/downloads` appears inside Arrflix is the same for every grab: a fact. Which folder a grab saves to can differ per grab: a decision.

A form field that changes what Arrflix *does* is a decision in disguise. It becomes a rule action, and the form keeps only what's needed to reach and identify the thing.

## Facts

- **On the entity.** A fact is stored on the connection, library or other entity it describes, and edited where that entity is edited. A downloader's path mappings belong in the downloader's dialog, not on a page of their own.
- **Detected before asked.** When Arrflix can find a fact out, it does, and only asks when it can't. The common case — every actor mounting storage at the same path — needs no input at all.
- **Verified with evidence.** A check reports what it found, so the user can judge it: "found `Some.Movie.2024.mkv` (4.2 GB) at `/data/torrents/…`", not a bare ✓. When the evidence is weaker, the wording says so.
- **Warn, don't block.** A fact that fails its check is saved after the user confirms, and the entity shows the problem until it's fixed. A setup is often half-wired while it's being built.

## Decisions

A decision is an action on an existing rule consumer — routing, quality profiles, name templates — or a new registry field those consumers can read. A decision that fits no consumer is a design question, never a new setting (see the [rules substrate](../rules/README.md) and its consumers).

Every decision slot is one of two kinds:

| Kind | Examples | With no rule |
| --- | --- | --- |
| **Optional** — absence is safe | category, save folder, start paused | Not sent. The external system's own default applies. There is no default setting. |
| **Required** — there must be an answer | downloader, library, name template | The catch-all rule answers. |

- **The catch-all rule** sits at the bottom of a consumer's list. Setup creates it, and it can be edited but not deleted. It is the only place a required slot's default lives, so "what happens to a grab" is answered in one place.
- **An optional slot has no default anywhere.** A user who wants a category on every grab writes a rule that matches everything.

## Keeping rules legible

Rules are the one place behaviour is configured, so they must stay readable as they grow.

- **Show the outcome.** The rule UI answers "what would happen to *this* grab?" by evaluating an example subject and showing which rule set each slot, from the evaluator's trace.
- **Small rules.** A rule sets only the slots it cares about. Slots it leaves unset come from the catch-all, so no rule repeats the defaults.

## Assisted setup

An assistant — in the app, or an MCP client — uses the same typed operations the UI uses, validated when they're saved. It can read check results (what a fact check found) and propose facts and rules. The user sees the outcome view for a proposed rule before it applies. An invalid rule is refused by the same save-time validation, whoever wrote it.

## Bookkeeping stays in Arrflix

Arrflix identifies the items it adds to a downloader by the downloader's own id or hash. It doesn't need a category or tag to recognise them, and it doesn't write markers for its own convenience. State the user needs — which downloads Arrflix abandoned, say — is shown in Arrflix, with an action the user takes.

## Applying it

| Setting | Kind | Where |
| --- | --- | --- |
| Downloader URL and credentials | fact | the downloader |
| Path mappings | fact | the connection they translate for (downloader; later media server) |
| Library root | fact | the library |
| Which downloader, library and name template | decision, required | routing; the catch-all rule |
| Category, save folder, start paused | decision, optional | routing; unset sends nothing |
| Which release | decision | quality profiles |
| Seeding limits | the downloader's own | set by the user in the downloader, scoped by category if they choose one |
| Downloads Arrflix abandoned | bookkeeping | Arrflix's Downloads page |

## What this pattern does not own

- The rules machinery — evaluator, Subject, field registry ([rules](../rules/README.md)).
- Each consumer's actions and reductions ([routing](../../modules/routing/README.md), [quality profiles](../../modules/quality-profiles/README.md), [name templates](../../modules/name-templates/README.md)).
- How a given fact is detected or verified ([path-mapping](../../modules/path-mapping/README.md), [connectivity health](../connectivity-health/README.md)).

## Doc neighbors

- [Rules](../rules/README.md) — the substrate every decision is expressed in.
- [Routing](../../modules/routing/README.md) — owns the required dispatch slots and the optional downloader-facing actions.
- [Path-mapping](../../modules/path-mapping/README.md) — the main example of a fact that is detected, verified and stored on its connection.
- [Downloaders](../../modules/downloaders/README.md) — connections whose forms hold facts only.
