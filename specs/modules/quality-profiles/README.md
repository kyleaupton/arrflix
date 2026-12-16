---
status: as-built
---

# Quality profiles — which release do we grab

> **Beyond what's built:** The engine (`internal/qualityprofile`), persistence, tier bindings, presets, and the admin API/UI are built and drive every autonomous pick. Unbuilt design: §Import-time re-gate (the engine's `ReGate` exists but nothing calls it), §Upgrade detection (the engine's `StrictlyBetter` exists but no upgrade flow uses it), indexer scoping (stored on the profile, applied nowhere), the gate/score display in §Interactive search escape hatch, and §Decision log.

This doc defines how Arrflix decides *which release* to grab when multiple are available. It captures the **tier ↔ profile** split, the selection algorithm at a conceptual level, the hard-gate / soft-score distinction, and the interactive-search escape hatch. It does **not** pin down data shapes or wire formats; those live in migration `0015_quality_profiles` and the handlers.

This doc is the companion to [tracking](../tracking/README.md). Tracking decides *when* to grab; quality profiles decide *what* to grab.

## TL;DR

- Two concepts: a **tier** is the user-facing simple choice (HD, 4K); a **profile** is the admin-managed config behind it.
- A tier resolves to a profile **per media type** — an HD-movie profile and an HD-series profile are distinct, because movie and episode releases have incompatible size ranges, release-group ecosystems, and quality lists. One user-facing label, type-scoped configs behind it. Profiles can also exist outside of tier designation, for admin / tracking use.
- Profile owns: quality list + ordering, cutoff, hard gates, soft scoring (custom formats), indexer scoping.
- **Bin vocabulary is per domain, owned by parsing.** [Parsing](../parsing/README.md#the-quality-attribute-core) is domain-dispatched: it detects the quality core and owns the projection `parsing.BinFor(source, resolution, modifier, domain)` onto the per-domain bin (`Bluray-2160p Remux` for series, `Remux-2160p` / `BR-DISK` for movies). The profile keys on the projected bin identity; it doesn't own the vocabulary tables. Same detection, two vocabularies; safe because every consumer (and parsing itself) is domain-scoped. See [Per-domain quality vocabulary](#per-domain-quality-vocabulary).
- Three admin-UX tiers: **preset** (90% of users), **profile editor** (power), **custom formats** (advanced). Defaults must be great; advanced surfaces stay hidden.
- Selection algorithm: filter by hard gates → pick best allowed quality bin with a release → pick highest-scored release in that bin → deterministic tie-break.
- **Hard gates remove**, **soft scores order**. Mixing them is the TRaSH-guides trap.
- **The same gates and scores run twice** (the second run is unbuilt): on the release's _advertised_ attributes to decide the grab, then on the file's _asserted_ (`ffprobe`) attributes at import — the **import-time re-gate**. Hard-fail on the real file → reject + blocklist + re-search; soft-fail → keep, penalize, log a hygiene finding. The file's recorded quality stays the **advertised** parse — the re-gate just validates it (a resolution lie hard-fails; `Source` is unverifiable either way).
- Interactive search is always one click away and bypasses automated selection (no profile runs on it today; audit rows are unbuilt).
- Requesters get zero in-tier control. Admins get all the knobs.

## Why "tier + profile" and not one knob

Different audiences need different surfaces:

- **Requesters** want one decision: "movie quality, please." Forcing them to think about Bluray vs WEB-DL or x265 vs x264 is hostile UX.
- **Admins** running monitoring need precise control: which release groups, which codecs, what's the cutoff, when do we upgrade.

A single "quality knob" can't serve both. So:

- **Tier** is the requester-facing concept. Today: `HD`, `4K`. The label tells a user what they're getting; the system handles the rest.
- **Profile** is the admin-facing config. The HD tier *resolves to* a specific profile that the admin has tuned — resolved **per media type**, so HD-for-movies and HD-for-series are separately tunable configs behind the one label. The 4K tier resolves to its own profiles. Profiles outside of tier designation can also exist — for example, a tracking record that wants a "best effort 720p" or a more aggressive "anime profile."

The tier is a **stable contract** with users. The profile is its **mutable implementation**. Admins can change what "HD" means without changing the request UX.

### The TRaSH-Guides cautionary tale

[TRaSH Guides](https://trash-guides.info/) exists because Sonarr/Radarr's quality system is too configurable. Most users can't write a custom format that scores releases the way they want. They copy/paste community-curated profiles and pray. That's a system that exported its UX work to a wiki.

The takeaway: **defaults must be great**, and **advanced configuration must be opt-in and visually separated**.

Three admin-UX tiers:

| Tier              | Surface                                                                                 | Audience                                 |
| ----------------- | --------------------------------------------------------------------------------------- | ---------------------------------------- |
| **Preset**        | "HD / 4K" radio buttons (a "Best available" tier is reserved for later); picks a curated profile under the hood        | 90% of users, including the *arr-replacement use case |
| **Profile editor**| Quality list ordering, cutoff, size limits, preferred release groups (as structured data)| Power users, on a clearly-marked "Advanced" tab |
| **Custom formats**| Full regex / rule-level scoring                                                         | Users who'd run TRaSH today              |

The profile editor should be expressive enough that the "Custom formats" tier is rarely needed.

## What a profile owns

A profile encodes the following concerns:

1. **Quality list with ordering** — a ranked list of acceptable bins (e.g., `2160p Bluray > 2160p WEB-DL > 1080p Bluray > 1080p WEB-DL > 1080p WEBRip`). Position = preference; first match wins. The list is drawn from the profile's domain bin vocabulary — a movie profile orders `Remux-2160p` / `BR-DISK`, a series profile orders `Bluray-2160p Remux`; the vocabularies themselves live in [parsing](../parsing/README.md#the-quality-attribute-core). The profile references each entry by its **bin identity** — the post-projection `(Source, Resolution, Modifier)` triple — never by the rendered display name (see [Bins as keys, not strings](#bins-as-keys-not-strings)).
2. **Quality size definitions** — per-bin `min` / `preferred` / `max` file sizes, runtime-scaled (Sonarr/Radarr's `QualityDefinition`). The **defaults are global per domain** — one movie size table, one series size table, mirroring *arr — because a sane movie size band rejects every episode and vice-versa (this is also why movie and series profiles are separate configs). A profile **references** these defaults and may **override** per-bin; the override layer is profile-owned, the defaults are not. One band feeds three places — a hard gate (outside `[min, max]` → reject), a soft score (closeness to `preferred` → bump), and the tie-break (size nearest `preferred`).
3. **Cutoff** — the quality at which we stop searching for upgrades. Once we have a file at or above cutoff, no further auto-search for this item.
4. **Hard gates** — filters that reject a release outright. Built: structural checks (bin allowed, `min_seeders`, runtime-scaled size band) then named condition-tree gates (`quality_profile.gates`, e.g. a blocklisted group). **Unbuilt:** indexer eligibility, and the per-gate `ffprobe`-verifiable tagging — each gate is designed to declare the **attribute axis** it reads and whether that axis is **`ffprobe`-verifiable**, so the [import-time re-gate](#import-time-re-gate) re-runs the verifiable subset automatically. See [Hard gates vs soft scoring](#hard-gates-vs-soft-scoring).
5. **Soft scoring** — preferences that contribute to a release's score within its quality bin (preferred release groups, codec preferences, audio, HDR variants, proper/repack). **There is no custom-format DSL** (see [open questions](#open-questions)): each scorer is a named `custom_format` row holding a [rule-substrate](../../patterns/rules/README.md) condition tree, and a profile assigns it a weight via `quality_profile_format`. The presets seed one (proper/repack); the API supports custom-format CRUD, while the UI shows them read-only. **v1 phase cap (accepted):** only signals parsing populates at `search` influence the grab pick — preferred release groups (`encode.release_group`) and proper/repack (`quality.is_repack`). **Codec / HDR / audio scoring is `import`-phase only** — advertised codec/HDR/audio aren't registered `search`-phase fields until parsing's codec/HDR/audio extraction lands, so those scorers inform the [re-gate](#import-time-re-gate) and the [upgrade comparison](#upgrade-detection), not the initial selection. See same section.
6. **Indexer scoping** — which indexers are eligible for searches under this profile. Default: all healthy indexers. Power-user feature, important for anime / region-specific content. **Unbuilt:** `quality_profile.indexers` (a `[]uuid.UUID`) is stored and round-tripped but nothing applies it — there is no UUID-keyed indexer entity yet (see [indexers OQ#9](../indexers/README.md#open-questions)).

**Notably *not* in the profile:**

- **Upgrade behavior (`auto` / `propose` / `none`)** lives on tracking, not profile. The profile defines what "better" *means*; tracking decides how aggressively to *act* on betterness. Different trackings can use the same profile with different upgrade strategies.
- **Search schedule** — also tracking's concern.

## Tiers

A tier is a small, system-recognized set of designations. A tier **resolves to a profile per media type** — the binding is keyed on `(tier, media_type)`, so the `HD` label points at one profile for movies and another for series, and profiles are correspondingly **type-scoped**. The binding is extensible to further keys (per requester-group, per library) but those are deferred — see [open questions](#open-questions).

This split is not cosmetic. Movie and episode releases have incompatible per-file size ranges (a sane movie size gate would reject every episode, and vice-versa), different release-group ecosystems, and TV-only concepts like season packs — it's the reason Sonarr and Radarr ship as separate quality systems.

Initial tier set:

- **HD** — the default tier. Resolves to the admin's HD movie / HD series profiles.
- **4K** — opt-in tier. Resolves to the admin's 4K profiles if 4K is enabled; otherwise absent from the request UI.

Tier registry is extensible (admins may want SD, 8K, "Source", or **"Best available"** — the no-ceiling tier whose profile orders every bin top-to-bottom with the cutoff at the ceiling — eventually), but it is HD and 4K today. The `(tier, media_type) → profile` binding is the `tier_binding` table, seeded (with the four preset profiles from `qualityprofile.DefaultProfiles()`) by `QualityProfileService.SeedDefaults` at startup. Presets are seeded only on a fresh install (no quality profile exists), and the grid only when it is empty, so a preset the admin deleted stays deleted after a restart. A profile bound to a tier can't be deleted: the delete is refused with a Conflict naming the cell ("bind another profile to 4K/movie first"), so a binding never cascades away. Adding a tier later is one tier value (the `tier_binding.tier` CHECK and `qualityprofile.AllTiers`) + one binding row + one permission + one curated preset. **"Best available" is a tier, not a preset or a profile flag** — it needs no mechanism HD and 4K don't already have (its "no ceiling" semantic is just a quality list spanning all bins with the cutoff at the top). Adding tiers later doesn't break existing requests because tier is a forward-compatible enum, not a freeform string.

Requesters select tier at request time, gated by the `requests.create:<type>:<tier>` permissions (e.g. `requests.create:movie:4k` — see [users](../users/README.md) and [Story 1](../../stories/01-happy-path-auto-approve.md)).

## Per-domain quality vocabulary

Movies and series **name the same release differently** — and the difference is domain-meaningful, not cosmetic. [Parsing](../parsing/README.md#the-quality-attribute-core) is domain-dispatched: it takes the domain at the call site, runs the domain-appropriate detection logic (Sonarr's for series, Radarr's for movies), produces the orthogonal **attribute core** `(Source, Resolution, Modifier, Revision)` as its internal representation, and owns the projection onto the per-domain **bin**. The profile keys its quality list on the projected bin:

```
input + domain  ──►  parsing detection (per upstream, verbatim)
                          │
                          ▼
                     QualityCore (Source, Resolution, Modifier, Revision)   [orthogonal, lossless]
                          │
                     parsing.BinFor(core, domain)
                          ├──► series bin vocabulary (Sonarr names)  ──► series quality lists
                          └──► movie  bin vocabulary (Radarr names)  ──► movie  quality lists
```

This is **not two quality systems** — the orthogonal core is the lossless interlingua (Sonarr's flat model is a degenerate projection of it). It's a presentation/binning layer: same core, two vocabulary tables, domain selected at parse time.

### Why the vocabularies diverge

Movies have tiers TV effectively doesn't. **Remux** is the sweet-spot tier for movie collectors (disc quality, no full-disc bloat), so Radarr promotes it to a **first-class top-level bin** that movie profiles routinely order on (`Remux-2160p > Bluray-2160p > …`); **BR-DISK** (full untouched disc) is likewise a real movie tier. TV rarely ships as remux or full disc, so Sonarr nests remux as a **modifier suffix** on the Bluray bin and never foregrounds either. So the two bin *structures* track what each domain's collectors actually gate on — flattening movies into Sonarr's nested naming loses information movie profiles need.

### The two vocabularies

Same core, projected two ways. The rows that **agree** (shared heritage — WEB-DL, WEBRip, HDTV, plain Bluray, resolutions) are most of the corpus; the divergence is concentrated in the disc modifiers:

| `QualityCore` | Series bin (Sonarr) | Movie bin (Radarr) |
| --- | --- | --- |
| `(BluRay, 2160p, REMUX)` | `Bluray-2160p Remux` | `Remux-2160p` |
| `(BluRay, 1080p, REMUX)` | `Bluray-1080p Remux` | `Remux-1080p` |
| `(BluRay, 2160p, BR-DISK)` | `Bluray-2160p` *(folded)* | `BR-DISK` *(own tier)* |
| `(BluRay, 1080p, NONE)` | `Bluray-1080p` | `Bluray-1080p` *(agree)* |
| `(WEB-DL, 1080p, NONE)` | `WEBDL-1080p` | `WEBDL-1080p` *(agree)* |
| `(HDTV, 1080p, RAWHD)` | `Raw-HD` | `Raw-HD` *(agree)* |

`seriesBin` appends the modifier as a suffix and folds `BR-DISK` into plain Bluray; `movieBin` promotes `REMUX` and `BR-DISK` to top-level bins. Both are pure functions of `(core, domain)`.

### Why per-domain bins are safe

Quality profiles are already `(tier, media_type)`-scoped — a profile applies to a movie library or a series library, never both (see [Tiers](#tiers)). And parsing is also domain-scoped at the call site. So per-domain bins create **zero** cross-domain inconsistency: every step from search candidate to import knows the domain authoritatively. A movie profile speaks `Remux-2160p`, a series profile speaks `Bluray-1080p`, the parse already rendered the right one, and that's exactly what a Sonarr + Radarr user expects.

### Bins as keys, not strings

A profile **references** bins to order and gate them, so a bin is a stable per-domain **key** (with a display name as a separate render), mirroring Sonarr/Radarr's quality-definition tables — not a free string the parser emits. The two vocabulary tables (the bin set + default ordering per domain, `parsing.Vocabulary(domain)`) are what makes **per-tool community config interop** (TRaSH-style custom formats, written separately for Sonarr and Radarr) possible at all.

Concretely, the key is the bin's `(Source, Resolution, Modifier)` triple **after projection** — the normalized, post-fold identity `BinFor` returns, which is 1:1 within a domain (a series BR-DISK release folds to the `Bluray-2160p` bin and keys as `(BluRay, 2160p, NONE)`). **Two keys coexist and must not be conflated:** the [persisted parse](../parsing/README.md#persisted-parse) (`file_origin.parsed`) stores the orthogonal **core** (pre-projection) — alongside the projected `bin_*` columns — while the profile's allowed-list (`quality_profile.bins`), cutoff, and size overrides store **bin identities** (post-projection, `parsing.BinKey`). The engine projects each candidate's core once via `parsing.BinFor` (`qualityprofile.BinOf`) and compares identity-to-identity. The trap to avoid is storing a raw core in the profile: a series profile listing `(BluRay, 2160p, BR-DISK)` would never match, because a real BR-DISK release projects to the `(BluRay, 2160p, NONE)` bin and the raw core never reaches the comparison. The rendered name is display-only — never persisted, never compared.

### Ownership

- **Parsing owns** the attribute core (`Source`, `Resolution`, `Modifier`, `Revision`), its per-domain detection logic, the bin rendering `bin(core, domain)`, and the two vocabulary tables (`seriesBins`, `movieBins`).
- **Quality profiles own** the ranked allowed-bin list, any per-bin size overrides (the size defaults are the global per-domain `quality_size_default` table, not profile-owned), the cutoff, hard gates, soft scoring, and indexer scoping. The profile consumes a `ParsedRelease`, calls parsing's projection to get the **bin identity**, and doesn't own the vocabulary.

With per-domain dispatch, the static parity allowlist holds one principled class: identity-independent quality (parsing OQ#13, a class-shaped `allowlistPredicate`). Radarr's `.mkv` extension defaults are handled by per-domain extension tables, and the bin field is `enforced=true` against both tools.

## The selection algorithm

Given a list of indexer search results for one want (already filtered by acquisition's exclusion and relevance gates), `Profile.Pick` runs:

1. **Quality detection.** Each release carries a parsed [attribute core](../parsing/README.md#the-quality-attribute-core) (parsing knew the domain at the call site), projected to its bin **identity** — the post-projection `(Source, Resolution, Modifier)` triple. No string comparison on the display name (see [Bins as keys, not strings](#bins-as-keys-not-strings)).
2. **Hard-gate filter** (`Profile.Gate`, first failure wins): bin not in the allowed list → reject; below `min_seeders` → reject (skipped when a simulation wasn't given seeders); outside the runtime-scaled size band (when the bin has a band and both size and runtime are known) → reject; then each named gate tree that evaluates `True` → reject. The reason is kept on the evaluation.
3. **Soft scoring.** Every surviving release gets a score: the sum of weights of custom formats whose tree evaluates `True`.
4. **Pick best bin.** Highest-ranked bin (per the profile's ordering) that contains at least one release.
5. **Pick best release in bin.** Highest-scored release in the chosen bin.
6. **Tie-break (deterministic).** If multiple releases tie on score, fall back to: seeders descending → size closest to the bin's scaled preferred size (smaller size when no band/runtime) → guid lexicographic. Deterministic so we don't flap on repeat searches.

The result is a `Selection`: the winner (nil if everything was gated out) plus every candidate's `Evaluation` (disposition, bin, score, reject reason, rule traces). A profile can be exercised against a single release via `POST /api/v1/quality-profiles/{id}/test` (`quality-test-profile`), which simulates the verdict a real grab would get: it takes the release (only `title` is required; `size`, `seeders`, `indexer`, `indexerId`, `categories` and the rest of the release fields are optional) and an optional `media` naming the title it is for, either a library `mediaItemId` (with `season` and `episode` for a series) or the facts themselves. The Subject is built the way acquisition builds it, in the profile's domain. An omitted input is unknown: the seeder minimum is skipped when seeders weren't given, the size band when size wasn't, or when a season pack or multi-episode release is given a series' facts, whose `runtime` is one episode's. The response is the `Evaluation` plus `missing`, the `{path, label}` of each unknown input the profile needed (see [Simulating](../../patterns/mcp/README.md#simulating)).

**Critical property: bin-first, not score-mixed.** A 720p with crazy good scoring should NOT beat a 1080p WEB-DL just because of custom formats. Quality bin dominates; scoring orders *within* bins. This matches Sonarr/Radarr default behavior.

(Radarr has a "format priority over quality" option for users who do want score-mixed. Adding that later is fine; default is bin-first.)

## Hard gates vs soft scoring

This distinction is load-bearing. Mixing them is what makes Sonarr quality configs unreadable.

| Behaviour              | Hard gate                                  | Soft score                                  |
| ---------------------- | ------------------------------------------ | ------------------------------------------- |
| Seeders                | Below min → reject                         | Higher seeders → small score bump (unbuilt; seeders only tie-break) |
| Size                   | Above max → reject; below min → reject     | Closer to ideal → small bump (unbuilt; closeness only tie-breaks) |
| Release group          | In blocklist → reject                      | In preferred list → big bump                |
| Quality bin            | Not in profile's allowed list → reject     | Position in list determines bin pick        |
| Codec                  | (Rare) banned codec → reject               | Preferred codec → bump                      |
| Indexer                | Not in profile's allowed set → reject (unbuilt) | (Not scored)                           |
| Audio / HDR variant    | (Rare) require Atmos? Probably soft only   | HDR10+/Atmos → bumps                        |
| Repack / Proper        | Not gated                                  | Bump for proper/repack                      |

**Heuristic for which is which:** "If I see a release that fails this rule, do I want it to *never grab* (gate) or just to *rank lower* (score)?" Most preferences are scores. Most safety/sanity checks are gates.

## Import-time re-gate

**Unbuilt in the pipeline.** The pure `Profile.ReGate` exists (gates → hard-fail; formats that scored at search but not at import → penalty + findings) but the importer doesn't call it. The selection algorithm above runs on the release's **advertised** attributes — the [parsed](../parsing/README.md) title is all we have before download. Advertised attributes are a _claim_. The same profile is therefore run a **second time at import**, against the file's **asserted** attributes (`ffprobe`/mediainfo on the actual bytes), to confirm we got what we grabbed.

The re-gate reuses the existing gate + score machinery — no new comparison system. The outcome maps onto the same gate-vs-score distinction:

| Re-gate outcome on the asserted file | Action |
| ------------------------------------ | ------ |
| **Passes** | Place the file normally. |
| **Hard-gate fail** (e.g., advertised 2160p, the stream is 1080p; or a quality bin we don't accept) | **Reject the import, blocklist the release, return the want to `searching`** so the pipeline re-grabs. The auto-recovery loop. |
| **Soft-score drop** (e.g., the "Atmos" claim is false but it's a fine 1080p) | **Keep the file**, apply the score penalty (lowering its recorded score), and log a [`quality/advertised-mismatch`](../hygiene/README.md) finding. No user notification — soft mismatches are common; the finding is there for anyone who cares. |

**What the re-gate can and cannot reject.** It only re-evaluates attributes `ffprobe` can actually assert — resolution, codec, HDR/DV, audio format, channels, bit depth. It **cannot** assert **source** (BluRay vs WEB-DL), edition, or release group (see the [parsing verifiable taxonomy](../parsing/README.md#what-ffprobe-can-and-cannot-verify)). So a hard gate on resolution _can_ reject a downloaded file; a hard gate on source _cannot_ — source-based gates stay advertised-trusted at import. The reject-vs-penalize partition is settled structurally in [open question 11](#open-questions).

**The file's recorded quality is the advertised parse, validated.** Arrflix persists the advertised `Quality` (the [parse snapshot](../parsing/README.md#persisted-parse)) as the file's recorded quality — there is **no** separate asserted bin, and `Quality` is never reconciled or mutated. The re-gate is what makes it trustworthy: a resolution mismatch hard-fails *before* the file is recorded, and `Source` is advertised-only (`ffprobe` can't see it). This recorded quality is what [upgrade detection](#upgrade-detection) compares and [name templates](../name-templates/README.md) render.

**Ownership.** The re-gate's pass/fail _logic_ lives here (it's the profile's gates and scores). The _pipeline step_ that invokes it, the blocklist, and the want-back-to-`searching` transition are [acquisition](../acquisition/README.md)'s; the [importer](../importer/README.md) supplies the asserted attributes and calls the re-gate before it hardlinks; the mismatch finding is [hygiene](../hygiene/README.md)'s. The profile only says "pass, penalize, or hard-fail."

## Upgrade detection

**Unbuilt in the pipeline.** The pure comparisons exist — `Profile.BelowCutoff`, `Profile.StrictlyBetter` (with an anti-flap delta), and `StrictlyBetterQuality` (used today only to supersede an open acquisition proposal with a better pick) — but no flow looks for upgrades after `available`, and `tracking.upgrade_behavior` is stored but inert. Once a want has been fulfilled (file imported), should we keep looking for better releases?

A release is **strictly better** than the current file if:

- It's in a higher-ranked quality bin than the current file, **or**
- It's in the same bin AND its score exceeds the current file's score by a configurable delta (anti-flapping).

The current file's bin and score are its recorded **advertised** values, validated by the [import-time re-gate](#import-time-re-gate) — so a soft-fail penalty (an over-advertised current file) correctly makes an honest release upgrade-eligible.

A want is **upgrade-eligible** if:

- Current file is below cutoff (the profile says "keep looking until you hit X").
- Tracking's `upgrade_behavior` is not `none`.

The action taken depends on tracking's `upgrade_behavior`:

- **`auto`** — the system replaces the current file. Existing hardlink is removed, new release is grabbed and imported.
- **`propose`** — the system queues an upgrade [notification](../notifications/README.md) ("Better release available — 4K Bluray 65GB, replace current 1080p WEB-DL 8GB?"). Requires one-tap approval. Default for most users.
- **`none`** — search stops once at-cutoff or as soon as any acceptable release is acquired (depending on whether cutoff is met).

`propose` is the recommended default. `auto` is for power users who trust the system; the failure mode (file swapped silently) is what makes Sonarr's auto-upgrade feel scary.

## Interactive search escape hatch

Auto-select is for monitoring and request-driven grabs. **Interactive search is for "I want to pick this one specifically"** — your manual workflow today.

Properties:

- Always available regardless of profile config.
- Shows *all* results from Prowlarr. **Unbuilt:** the profile's hard gates and scoring informing the *display* (rejected releases shown but marked, scored releases sorted) — today no profile runs on interactive results, and the user can pick any release.
- A user-picked release still flows through the same download → import pipeline.
- **Unbuilt:** the choice logged in the decision log as a manual override, with the user ID.

Interactive search bypasses the automated selection algorithm; it does not bypass the system. Hardlinks, name templates, library logic all still apply.

## Decision log

**Unbuilt** — the `Selection` is logged, not persisted. Every release considered by the quality engine produces an audit row, written by [acquisition](../acquisition/README.md) as part of the system-wide [decision-artifact pattern](../../patterns/audit/README.md). This is what powers the "why didn't this download?" debugger.

Fields (conceptual — not data shape):

- The want this decision belongs to
- The search run identifier (so we can show "the last search saw N releases")
- Release identity (indexer, guid / infohash, title)
- Decision: `grabbed`, `runner_up`, `rejected`, `manual_override`
- Reason: structured (`gate: min_seeders`, `actual: 2`, `threshold: 5`) plus a human-readable summary
- Score (if scored)
- Timestamp

The decision log is **append-only**, retained for some bounded window (TBD — likely 30–90 days). It's not the source of truth for "what got grabbed" (the want and download_job are); it's the source of truth for "why."

## What quality profile does NOT own

To keep scope tight, these adjacent concerns live elsewhere:

- **Search execution** — the [acquisition](../acquisition/README.md) worker runs searches and hands results to the quality engine. The profile is consulted; it doesn't run.
- **Tracking lifecycle** — tracking owns `active / paused / archived / canceled`.
- **Upgrade behavior strategy** — tracking decides `auto / propose / none`.
- **Notification routing** — when an upgrade is proposed or a grab happens, [notifications](../notifications/README.md) routes the event. Profile just provides the data ("here's the proposed release").
- **Quality detection / release-name parsing and bin projection** — owned by [parsing](../parsing/README.md), which produces the [attribute core](../parsing/README.md#the-quality-attribute-core) and the per-domain [bin projection](#per-domain-quality-vocabulary). The profile consumes both (and, by design, asserted `ffprobe` attributes); it parses neither.
- **The asserted-attributes extractor** (`ffprobe`/mediainfo) — a sibling extractor ([importer](../importer/README.md) / [scan](../scan/README.md)); the profile consumes `MediaInfo`, it doesn't probe.
- **Re-gate orchestration and want recovery** — the import-time re-gate's _logic_ lives here, but the _pipeline step_, the blocklist, and the want-back-to-`searching` transition are [acquisition](../acquisition/README.md)'s.
- **The advertised-vs-asserted mismatch finding** — surfaced by [hygiene](../hygiene/README.md) (`quality/advertised-mismatch`); the profile produces the delta, hygiene presents it.
- **Indexer management** — adding, removing, health-checking indexers. Profile references indexers by ID.
- **Decision log storage** — profile produces events; decision log persists them.
- **Exact data shapes** — column types, indexes, foreign keys, API contracts. Deferred.

## Interactions

| Neighbor                | How quality profile interacts                                                                 |
| ----------------------- | --------------------------------------------------------------------------------------------- |
| **Tracking**            | Tracking references a profile by ID. Same profile can be used by many tracking records.       |
| **Requests**            | Request specifies a tier; request service resolves `(tier, media type) → profile` when spawning the tracking (media type is known at spawn). |
| **Wants**               | Each want snapshots the tracking's `quality_profile_id` at creation. NULL for a manual grab (no selection policy). |
| **[Acquisition](../acquisition/README.md) worker** | `QualityProfileService.Pick` resolves the want's profile and gates + scores search results. |
| **Indexer service**     | Profile references the indexer set (full or scoped) for searches (unbuilt).                   |
| **[Parsing](../parsing/README.md)** | Produces advertised quality from titles and (via the `ffprobe` extractor) asserted `MediaInfo`; the profile consumes both, parses neither. |
| **[Importer](../importer/README.md)** | Unbuilt: runs the import-time re-gate before placement — provides asserted attributes, calls the profile, acts on pass / penalize / hard-fail. |
| **[Hygiene](../hygiene/README.md)** | Surfaces the advertised-vs-asserted delta as `quality/advertised-mismatch`. |
| **Decision log**        | Every gate/score decision becomes a log entry (unbuilt).                                      |
| **Interactive search**  | Bypasses gating/scoring for selection; displaying them and logging the override is unbuilt.   |
| **[Notifications](../notifications/README.md)** | Profile + tracking together produce upgrade-available events that notifications routes. |

## UI naming

Internal model name: **profile** (with optional **tier** designation).
User-facing UI: requesters see "**Quality**" with options "HD" / "4K"; admins see "**Quality profiles**" and edit them. The word "profile" is admin vocabulary; the word "tier" is internal vocabulary.

## Open questions

1. **Custom formats. (v1 scope resolved; v2 is a fast-follow, not a rebuild.)** There is no separate "custom-format DSL" to build — a scorer **is** a [rule-substrate](../../patterns/rules/README.md) condition tree + a weight, and the evaluator, typed conditions, registry, and rule-builder UI already shipped with [routing](../routing/README.md). "v1 ships no custom-format DSL" is purely a **UI-scope** decision: v1 authors scorers as **preset-seeded** formats and defers the user-facing authoring surface. To make that surface a zero-migration addition, persist scorers the *arr way **now**: a reusable named **`custom_format`** entity (id, name, domain, condition tree) plus a per-profile **weight assignment** (a profile references a format with its own weight). v1 only *seeds* preset formats; the pure engine sees a resolved `(tree, weight)` and the reference→tree resolution is a service concern. **The fast-follow has two halves, both additive:** (a) enable create/edit of `custom_format` rows in the UI (the v1 "Custom formats" tab shows seeded formats read-only until then); (b) register advertised **codec / HDR / audio** as `search`-phase fields once [parsing](../parsing/README.md)'s extraction lands, so those formats influence the grab pick and not only the [re-gate](#import-time-re-gate) (the [v1 phase cap](#what-a-profile-owns)). Neither half changes the schema or the engine.
2. **Profile scoping per library.** Are profiles global, or do they scope to a library (e.g., the kids library uses a different HD profile)? Tracking already references profiles by ID, so per-library could just be a default mapping. Decide when multi-library UX gets more attention.
3. **Predefined vs admin-editable quality list.** Ship a predefined set (Bluray-2160p, Bluray-1080p, WEB-DL-1080p, etc.) and allow admins to add. Sonarr does this. Probably correct; confirm in iteration 2. The predefined set is **per domain** now — the movie default list includes `Remux-*` / `BR-DISK`, the series default doesn't (see [Per-domain quality vocabulary](#per-domain-quality-vocabulary)).
4. **Quality detection (release-name parsing).** How robust is our parser? Sonarr's gets it wrong sometimes; users override individual releases manually. We likely need the same fallback ("mark this release as 1080p Bluray even though we parsed it as 1080p WEB-DL"). Surface in UI.
5. **Score-based selection mode (Radarr-style).** Some users want "format preferred over quality" — a high-scored 720p beats a low-scored 1080p. Default is bin-first; this is an opt-in mode. Add later if demand emerges.
6. **Indexer health and tier interaction.** What if all indexers for the 4K tier are unhealthy? Pause 4K tier searches? Notify admin? Or just keep retrying with back-off? Cross-cutting concern with indexer-health subsystem.
7. **Upgrade anti-flapping delta.** "Better by N score" — what's N? Configurable per profile? Single global? Likely a sane default (e.g., +50 score on a 100-point scale) with opt-in override. Pin in iteration 2.
8. **Tracking-specific scoring overrides.** Could a tracking record override scoring rules for a specific series? "For this anime, prefer x265 +500 even though the global profile prefers x264." Maybe later; iteration 1 says no — profile is the unit.
9. **Decision log retention.** Owned centrally by the [audit pattern](../../patterns/audit/README.md). The trade-off (forever for grabbed, short for rejected) is captured there; nothing for quality-profiles to decide.
10. **Tier mismatch UX (Story 3).** When a user requests 4K but only HD is permitted, do we: (a) hide the 4K option entirely, (b) show it disabled with a "why?", or (c) show it enabled but route to admin approval? This is exactly Story 3's job to resolve — flagging it here as a quality-profile-adjacent question.
11. **Import-time hard-fail boundary. (Partition resolved; magnitude deferred.)** The reject-vs-penalize partition is settled **structurally**: every gate declares which **attribute axis** it reads and whether that axis is **`ffprobe`-verifiable** (resolution / codec / HDR / audio = verifiable; source / edition / group = not). At import the re-gate runs **only the verifiable-tagged gates** — a verifiable hard gate that fails on the asserted file rejects (blocklist + re-search), and non-verifiable gates stay advertised-trusted by construction, with no hand-maintained list to keep in sync. What remains for iteration 2 is purely the **soft-fail penalty magnitude** (and its relation to the upgrade anti-flapping delta), not the partition.
12. **Confidence-aware selection. (Deferred — architecture preserved.)** Parsing emits per-field [confidence](../parsing/README.md#per-field-confidence--provenance), but today it is effectively binary (`0.9` detected / `0` absent) and not yet calibrated. Iteration 1 therefore **gates and scores on the parsed value and ignores confidence**; the escape hatch for a wrong parse is the manual quality override (OQ#4), not a confidence threshold. The architecture is kept open: the selection engine consumes the **full `ParsedRelease`** (the `Field[T]`-wrapped quality, never the confidence-stripped `Values()` projection), so when [corpus calibration](../parsing/README.md#open-questions) yields graded, per-axis confidence, gating can become **confidence-aware escalation** — a low-confidence parse *softens* a hard gate (hold for interactive / manual review with a decision-log reason) rather than triggering a confident auto-reject. The prerequisite is upstream (graded, per-axis confidence); the consumer-side seam is the only thing pinned here.

## What we're explicitly not deciding here

- Exact table names, columns, indexes
- API endpoint shapes
- Custom format DSL / regex / rule grammar specifics
- The release-name parser implementation (owned by [parsing](../parsing/README.md))
- The soft-fail penalty magnitude for the import-time re-gate (the reject-vs-penalize *partition* is resolved structurally — see [open questions](#open-questions))
- Indexer-management UX
- The exact set of preset profiles shipped out of the box
- Cost-of-storage / disk-aware policies (separate subsystem)

Each of those gets its own pass (or its own spec) once this model holds up against more stories.
