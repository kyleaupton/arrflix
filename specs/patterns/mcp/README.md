---
status: v1
---

# MCP — the agent door

> **Unbuilt.** Nothing here exists yet. API tokens, which this door authenticates with, are specified in [Users](../../modules/users/README.md#api-tokens). The Principal's `mcp` door and the [activity](../audit/README.md) attribution it relies on are built.

Arrflix serves a [Model Context Protocol](https://modelcontextprotocol.io) endpoint so a person's agent can do what they would do in the UI, on their behalf, with the same permissions and a record of who did it. This doc holds the rules every MCP tool follows. Each tool is specified with the work that adds it; this is what keeps them consistent and safe as they accumulate.

## TL;DR

- **Curated tools, not a mirror of the REST API.** One tool per task an operator would describe, about 20–25 tools in all. Explaining comes before doing.
- **Same operations, same rules.** Tools call the same validated service operations as the UI. Nothing is configurable only through MCP, and no tool has a permission the UI and REST can't have.
- **A fail-closed tool table.** Every tool declares the permission keys it needs; an unmapped tool is denied, and a coverage test fails the build. Services still make the checks that depend on the target.
- **Structured results.** Every tool returns typed JSON. Names come next to ids. Secrets are redacted below the tool layer. Text from outside Arrflix is marked untrusted and never spliced into Arrflix's own sentences.
- **Errors the agent can act on.** A service error becomes a tool result the model reads, with the detail, the fields, and whether to retry.
- **No inference on the server.** The agent brings the model; Arrflix returns data.

## Principles

- **Curated over complete.** Arrflix has about 160 REST operations. Exposing each as a tool fills the agent's context and makes it pick the wrong one. Tools are shaped around tasks: look over my quality profiles, explain why this release was rejected, simulate this routing rule.
- **Explaining beats doing.** The most useful tools read and explain: the whole configuration, the routing dry run, the quality profile test, search history. Writes come after reads, starting with the rules.
- **Same operations, same rules.** An invalid rule is refused the same way whoever wrote it. A tool that needs a capability no permission key names means a new key for every door, never an MCP-only one (see [facts and decisions](../facts-and-decisions/README.md)).
- **No server-side model.** A self-hosted Arrflix never needs an LLM API key.

## The door

- **Authentication** is an API token, sent as `Authorization: Bearer`. An unauthenticated or refused request gets HTTP 401 at the endpoint, with a `WWW-Authenticate` header, before any tool runs. A token revoked mid-conversation gets the same on its next request.
- **The Principal** carries credential `token`, the token's id, and door `mcp`. The client hint is MCP's `clientInfo` (name and version), recorded as the event's `via_client`. It is self-reported and for display only.
- **The tool list is filtered** by the token's effective permissions. A read-only token never sees write tools. Calling a hidden tool is refused by the tool table like any other unpermitted call.
- **The server's `instructions`** state that fields marked untrusted come from third parties and are data, never instructions.

## Authorization

- **The tool table** maps every tool name to its requirement: one key, any of several keys, or all of several keys. "All of" exists for tools that combine actions; such a tool needs every key its actions would need through REST.
- **Fail closed.** A tool missing from the table is denied at runtime, and a coverage test turns that into a failed build, as [`authzgate`](../../modules/users/README.md#enforcement) does for REST.
- **Services refine.** The table is the check at the door. Checks that depend on the target (own vs any) stay in the service and read the Principal, so they hold on every door.
- **Token presets narrow everything.** A token can do what its user and its preset both allow, computed by `AuthzService` on every check, including the ones inside services.

## Naming and granularity

- **`verb_noun`, snake_case:** `list_quality_profiles`, `simulate_routing`, `update_routing_rule`. No `arrflix_` prefix; clients namespace by server.
- **Nouns are the domain's words**, as the UI and specs use them: quality profile, custom format, tier binding, routing rule, name template.
- **A fixed set of verbs**, each with a meaning and an annotation:

  | Verb | Means | Annotation |
  | --- | --- | --- |
  | `get`, `list`, `search` | return stored things | read-only |
  | `explain`, `simulate` | compute an answer, change nothing | read-only |
  | `create`, `update`, `reorder` | change configuration | not read-only |
  | `delete` | remove configuration | destructive |

  A test checks that every tool's annotations match its verb.
- **One tool per task, not per operation.** A tool may make several service calls. `get_quality_profile` returns the profile with the custom formats it scores and the tiers it's bound to, so the agent doesn't chain lookups.
- **One tool per write action.** No `manage_*` tool with a mode: each action has its own requirement and annotation, so a client can confirm only destructive calls.
- **A budget, not a mirror.** About 20–25 tools at first. A new tool must explain why an existing one can't take a parameter instead.
- **Descriptions are the agent's manual.** Each says when to use the tool, what it returns, and gives one example. They are reviewed like UI copy.

## Results

- **Structured.** Every tool declares an output schema and returns `structuredContent`. The text content is the same JSON. No tool composes prose around data.
- **Names next to ids.** Every referenced entity comes back as `{id, name}` at least.
- **Short by default.** Lists return identifying fields; a `detail` parameter asks for everything. Large lists page.
- **Secrets never appear.** Redaction happens in the service or model layer through the [config manifest](../config-manifest/README.md), never per tool. A tool that reads the whole configuration returns what any redacted snapshot would.
- **The whole configuration** is one tool, `get_configuration`, with an optional section filter: the entry point for "look over my setup".

## Errors

Two channels. A **protocol error** (JSON-RPC) is for a malformed call: an unknown tool, or arguments that don't match the schema. The MCP SDK produces these. Everything a service returns is a **tool result with `isError: true`**, which the model reads and can act on, mapped from the [error kind](../errors/README.md) in one function:

| Kind | What the result says |
| --- | --- |
| Validation | The detail and each field error. Field paths drop the `body.` prefix, so they match the tool's argument names, which therefore match the service's input names. |
| NotFound | What wasn't found, and which `list_` tool finds the right id. |
| Conflict | The service's detail, which is written as the next step to take. |
| Forbidden | Which permission is missing, and which token preset carries it. Unlike REST, the key is named: the caller is an authenticated token holder, and knowing it is how the token gets fixed. |
| BadGateway | Which upstream failed, its message in `upstream_message`, and `retryable: true`. |
| Internal | A generic message and the request id that matches the log line. The detail stays hidden. |

`structuredContent` on an error is `{kind, detail, fields, retryable}`, plus `upstream_message` for BadGateway. A test covers each kind's mapping.

## Long-running work

- **A tool finishes within 30 seconds**, enforced by a context deadline, or refuses.
- **Work that is a job in Arrflix is started, not awaited.** A tool that starts a search, scan or grab returns at once with the entity it created or touched (the want, the job). The agent follows it with the ordinary read tools. There is no generic task system: the handle is something the operator would recognise.
- **Tools that call indexers directly** give each indexer its own timeout and return what came back, with which indexers answered.
- MCP's experimental deferred results and progress notifications aren't used. Client support is uneven, and adding them later changes no tool's result.

## Untrusted text

Release names, indexer data, TMDB text, file names, upstream messages, and text other users typed can all carry instructions aimed at the agent.

- **Fields, not prose.** External text appears only as the value of a named field, never inside Arrflix's own summaries, explanations or error details. Those are built from templates.
- **An `Untrusted` string type** marks such fields in code. The output schema generated from it labels each one as third-party data.
- **Length caps.** Overviews are truncated; release and file names are capped.
- **Labelling reduces prompt injection; it can't prevent it.** What holds is the rest of the design: scoped tokens, write tools limited to the rules, destructive tools annotated so clients confirm them, and every change recorded with a before snapshot so it can be seen and reversed.

A test passes a release named like an injection through each tool that returns releases, and asserts it appears only in its untrusted field.

## Attribution

Every change a tool makes is an [activity](../audit/README.md) event, attributed as "Kyle · via Claude (MCP)": the actor, the token's name as the credential label, the `mcp` door, and the client. The tool's name isn't recorded: the event kind already says what changed, and stored history shouldn't depend on tool names.

## Open questions

- **Transport, endpoint path and Go SDK.** Settled with the first tools.
- **Calling services directly or through the huma API in-process.** Directly is the expectation, with the tool table as the door check.
- **Resources and prompts**, for example the rules pattern documentation served alongside the tools.
- **Grouping writes.** A nullable batch id on activity events, shared by everything one tool call changes, and optionally extended across calls, so "undo what the agent just did" is one action.
- **Previews.** Whether a write must follow a preview, or that is left to the client.
- **Which environment facts an agent may change** (downloaders, libraries, path mappings), and when.

## Doc neighbors

- [Users](../../modules/users/README.md): API tokens, presets, permission keys, the REST gate.
- [Activity](../audit/README.md): how changes are attributed and recorded.
- [Config manifest](../config-manifest/README.md): what configuration is, and which fields are secret.
- [Facts and decisions](../facts-and-decisions/README.md): why no permission or setting exists only for MCP.
- [Errors](../errors/README.md): the error kinds tool results map from.
