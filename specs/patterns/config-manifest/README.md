---
status: v1
---

# Config manifest — what counts as configuration

> **Stub.** This doc names the problem and the boundary. The manifest's exact form, the export format and versioning are open.

Configuration is the set of entities a person sets up to make Arrflix behave the way they want, as opposed to the state Arrflix accumulates by running. The manifest is the one place that says which entities those are, which of their fields are secret, which are tied to one environment, and how they refer to each other. Every feature that treats "the configuration" as a whole reads it from here instead of keeping its own list.

> **Beyond what's built:** all of it. No code distinguishes configuration from state; each settings area is its own handler, service and table. V1 builds only the classification and secret fields, with a coverage test (`REQ-ACT-004`), for [activity](../audit/README.md)'s configuration-change events. Export, import, versions and the MCP read are unbuilt design.

## TL;DR

- **One list of config entities**, each with its secret fields, its environment-bound fields and its references to other entities.
- **Builds on [facts and decisions](../facts-and-decisions/README.md).** Decisions (rules) are portable between instances. Facts (URLs, paths, credentials) are tied to one environment. Secrets never leave the instance.
- **Consumers:** [activity](../audit/README.md) config-change events (which changes are recorded, which fields are redacted), and later export/import, whole-config versions, and an MCP read of the whole setup.

## What is configuration today

| Group | Entities | Portability |
| --- | --- | --- |
| **Rules** (decisions) | `quality_profile` + `quality_profile_format`, `custom_format`, `quality_size_default`, `tier_binding`, `routing_rule`, `name_template` | Portable |
| **Environment** (facts) | `downloader`, `library`, `path_mapping`, `email_provider`, `vapid_config` | Bound to the instance; secrets present |
| **Settings** | `app_setting` keys | Per key — some decisions, some facts, some secrets (the TMDB key) |

**Not configuration:**

- **People and access** — users, roles, grants, invites, sessions, notification preferences, push subscriptions. Instance data: who uses this server, not how it behaves.
- **State** — media, files, wants, tracking, requests, jobs, matches, notifications. What Arrflix has done.
- **Indexers** — configured in Prowlarr and stored in Prowlarr's database. Arrflix's configuration does not include them, so neither does an Arrflix export.

## What the manifest declares per entity

- **Identity across instances.** References are written by a stable natural key (a library's name, a profile's name) when exported, never by UUID, so an import can resolve them on another instance.
- **Secret fields.** Never exported, never in an event snapshot, write-only on the wire. Today: `downloader.password`, `email_provider.password`, `vapid_config.private_key`, and the `app_setting` keys marked `Sensitive` in `backend/internal/service/settings_schema.go` (`tmdb.api_key`). That schema is already a manifest for settings in miniature: a declared list of keys with types, defaults and a secret flag.
- **Environment fields.** Exported, but flagged as likely to need remapping on import: URLs, hosts, root paths, path-mapping bases.
- **Dependencies.** What must exist before this entity can be imported (a routing rule needs its library, downloader and name template).

## Consumers

| Consumer | Uses the manifest for |
| --- | --- |
| [Activity](../audit/README.md) | Which changes write config-change events; which fields to redact in snapshots |
| Export / import | Backup, moving to new hardware, sharing a rule set — unbuilt |
| Whole-config versions | "How was everything set up on Tuesday", restore to a version — unbuilt |
| MCP | One read of the whole setup, for an agent to audit — unbuilt |

## Open questions

1. **Where the manifest lives.** Code (a registry each config service registers into), a declarative file, or struct tags on the domain types? It must be checkable: a test that fails when a new config table isn't classified, the way `authzgate`'s coverage test fails on an unmapped operation.
2. **Export format.** One JSON/YAML document? Grouped by entity type? Versioned schema so an older export imports into a newer Arrflix?
3. **Import semantics.** Merge vs replace; what happens to an entity that exists in both; facts that need remapping (prompt, or a mapping file like the CLI at work uses).
4. **Partial exports.** Rules only (shareable — "my 4K setup") vs everything.
5. **Versions.** A whole-config snapshot per change, per batch, or on demand? Built from activity's per-entity snapshots, or stored independently?
6. **`app_setting` classification.** Per-key: which keys are decisions, facts, secrets — and whether some decisions there should be rules per [facts and decisions](../facts-and-decisions/README.md).

## Neighbors

- [Facts and decisions](../facts-and-decisions/README.md) — the portable vs environment-bound split this builds on
- [Activity](../audit/README.md) — first consumer
- [Rules](../rules/README.md) — the decisions this exports
