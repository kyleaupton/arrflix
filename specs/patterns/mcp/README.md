---
status: v1
---

# MCP — the agent door

> **Built**, in `backend/internal/mcpserver`. V1's requirements are `REQ-MCP-*` in [V1.md](../../V1.md#agent-access--mcp).

Arrflix serves a [Model Context Protocol](https://modelcontextprotocol.io) endpoint so a person's agent can do what they would do in the UI, on their behalf, with the same permissions and a record of who did it. This doc holds the rules every MCP tool follows, and the list of V1's tools. Each tool's exact shape is specified with the work that adds it.

## TL;DR

- **Curated tools, not a mirror of the REST API.** One tool per task an operator would describe, about 20–25 tools in all. Explaining comes before doing.
- **Same operations, same rules.** Tools call the same validated service operations as the UI. Nothing is configurable only through MCP, and no tool has a permission the UI and REST can't have.
- **A fail-closed tool table.** Every tool declares the permission keys it needs; an unmapped tool is denied, and a coverage test fails the build. Services still make the checks that depend on the target.
- **Structured results.** Every tool returns typed JSON. Names come next to ids. Secrets are redacted below the tool layer. Text from outside Arrflix is marked untrusted and never spliced into Arrflix's own sentences.
- **Errors the agent can act on.** A service error becomes a tool result the model reads, with the detail, the fields, and whether to retry.
- **Writes are grouped and reversible.** Changes made together share a batch, and a batch is undone as one action.
- **No inference on the server.** The agent brings the model; Arrflix returns data.

## Principles

- **Curated over complete.** Arrflix has about 160 REST operations. Exposing each as a tool fills the agent's context and makes it pick the wrong one. Tools are shaped around tasks: look over my quality profiles, explain why this release was rejected, simulate this routing rule.
- **Explaining beats doing.** The most useful tools read and explain: the whole configuration, the routing dry run, the quality profile test, search history. Writes come after reads, starting with the rules.
- **Tools call services directly**, not the REST API in-process. The tool table is the check at this door, as the gate is at the REST one.
- **Same operations, same rules.** An invalid rule is refused the same way whoever wrote it. A tool that needs a capability no permission key names means a new key for every door, never an MCP-only one (see [facts and decisions](../facts-and-decisions/README.md)).
- **No server-side model.** A self-hosted Arrflix never needs an LLM API key.

## The door

- **Endpoint.** `/mcp`, served by the Arrflix binary over streamable HTTP, with the official Go SDK (`github.com/modelcontextprotocol/go-sdk`). It sits outside `/api/v1` because it isn't part of the versioned REST API.
- **Stateless.** Every request stands alone, so a restart drops no session and authorization is decided each time.
- **Authentication** is an API token, sent as `Authorization: Bearer`. An unauthenticated or refused request gets HTTP 401 at the endpoint, with a `WWW-Authenticate` header, before any tool runs. A token revoked mid-conversation gets the same on its next request. A session JWT is refused: this door takes API tokens only.
- **The check is attached to the route.** `ChiJWT` passes any path outside `/api/v1/` through unauthenticated, so `/mcp` has its own middleware, added where the handler is mounted, sharing `ChiJWT`'s token check. A test calls `/mcp` with no token, a bad token and a session JWT, and expects 401 for each.
- **Reaching it.** nginx (both configs) and the Vite dev server proxy `/mcp` to the API, and the service worker leaves it alone. `/.well-known/` returns 404 rather than the app's HTML, so a client probing for OAuth gets a clear no.
- **The SDK's localhost protection is off.** It refuses a request that arrives over loopback with a public `Host`, which is what nginx sends. It guards unauthenticated local servers against DNS rebinding; here every request needs a token.
- **The Principal** carries credential `token`, the token's id, and door `mcp`. The client hint is MCP's `clientInfo` (name and version), recorded as the event's `via_client`. A client on an older protocol version may send `clientInfo` only when it connects, which a stateless server doesn't remember; the hint is then the User-Agent. It is self-reported and for display only.
- **The tool list is filtered** by the token's effective permissions. A read-only token never sees write tools. Calling a hidden tool is refused by the tool table like any other unpermitted call.
- **The server's `instructions`** state that fields marked untrusted come from third parties and are data, never instructions.

## Authorization

- **The tool table** maps every tool name to the keys it needs, all of them. A tool that combines actions needs every key its actions would need through REST.
- **Fail closed.** A tool missing from the table is denied at runtime, and a coverage test turns that into a failed build, as [`authzgate`](../../modules/users/README.md#enforcement) does for REST.
- **Not only tools.** The table is keyed by kind and name, so a resource, prompt or skill added later declares its requirement in the same place and is denied without one. A request for any other MCP method is refused until the gate has a check for it.
- **Services refine.** The table is the check at the door. Checks that depend on the target (own vs any) stay in the service and read the Principal, so they hold on every door.
- **Token presets narrow everything.** A token can do what its user and its preset both allow, computed by `AuthzService` on every check, including the ones inside services.

## Naming and granularity

- **`verb_noun`, snake_case:** `get_configuration`, `simulate_routing`, `update_routing_rule`. No `arrflix_` prefix; clients namespace by server.
- **Nouns are the domain's words**, as the UI and specs use them: quality profile, custom format, tier binding, routing rule, name template.
- **A fixed set of verbs**, each with a meaning and an annotation:

  | Verb | Means | Annotation |
  | --- | --- | --- |
  | `get`, `list`, `search` | return stored things | read-only |
  | `explain`, `simulate` | compute an answer, change nothing | read-only |
  | `create`, `update`, `reorder` | change configuration | not read-only |
  | `delete` | remove configuration | destructive |
  | `undo` | reverse a batch of changes | destructive |

  A test checks that every tool's annotations match its verb.
- **One tool per task, not per operation.** A tool may make several service calls. `get_title` returns a title's status with its wants and downloads, so the agent doesn't chain lookups.
- **One tool per write action.** No `manage_*` tool with a mode: each action has its own requirement and annotation, so a client can confirm only destructive calls.
- **A budget, not a mirror.** About 20–25 tools at first. A new tool must explain why an existing one can't take a parameter instead.
- **Descriptions are the agent's manual.** Each says when to use the tool, what it returns, and gives one example. They are reviewed like UI copy.

## V1's tools

| Tool | Does | Needs |
| --- | --- | --- |
| `get_configuration` | The whole setup, redacted, with an optional section filter. Includes the fields conditions can use. | every read key its sections need |
| `simulate_quality` | Runs one or more releases against a profile: the winner, and why each other lost | `admin.rules.read` |
| `simulate_routing` | Which rules match a release, and where it would go | `admin.rules.read` |
| `search_library` | Finds titles in the library | `library.read` |
| `get_title` | A title's status, wants and downloads | `library.read` and `jobs.read` |
| `get_search_history` | What a want's searches found and why each release was rejected: the summary, the latest search (or a named earlier one) with how each indexer answered and a page of its releases, counts by verdict and by rejecting check over the whole search, and the searches whose result changed | `jobs.read` |
| `list_configuration_changes` | What changed, who changed it and through what, with the batch each change belongs to | `activity.read` |
| `create_`, `update_`, `delete_` for `quality_profile`, `custom_format`, `routing_rule`, `name_template` | Change one rule entity | `admin.rules.write` |
| `update_tier_binding` | Binds a profile to a tier | `admin.rules.write` |
| `reorder_routing_rules` | Sets the order rules are evaluated in | `admin.rules.write` |
| `undo_changes` | Reverses a batch | `admin.rules.write` |

That is 22. There is no audit tool: the agent finds contradictions by reading the configuration and confirms them by simulating.

## Simulating

A simulation that disagrees with the real decision is worse than none.

- **The same Subject.** A simulation builds its Subject the way acquisition does: the release's title, size, seeders, indexer and categories, plus the media facts of the title it is for. The agent names a library title or gives the facts itself.
- **Both dry runs are simulations.** `quality-test-profile` and `routing-evaluate` take a release (only its title is required; the other fields are `routing-evaluate`'s candidate field names) and, optionally, the title it is for: a `mediaItemId` (with `season` and `episode` for a series), whose facts come from the database, or the facts themselves (`title`, `year`, `runtime`, `season`, `episode`, `episodeTitle`). They build their Subject with the builder acquisition uses (`buildSubject` in `internal/service`), so a pack is sized against its covered episodes there too. Given facts, `runtime` is one episode's: a single episode is sized against it, but a season pack or multi-episode release leaves the runtime unknown, so its size band is skipped and `media.runtime` is reported missing rather than the pack being judged against one episode. A library title of the other media type, both forms together, or a season or episode on a movie is a Validation error naming the field; an unknown title, season or episode is NotFound. Simulating reads only and calls nothing outside Arrflix.
- **Say what's missing.** An input that wasn't given is unknown, never zero: a rule comparing it is `Unknown`, and the seeder minimum or size band it feeds is skipped. `media.type` is always known. The result's `missing` lists, as `{path, label}`, each unknown input that a check or condition asked for (a gate or format condition, an evaluated routing rule, the seeder minimum, or a size band's `candidate.size` and `media.runtime`), so a verdict resting on an absent size isn't read as final. A later-phase field isn't missing. An explicit 0 is a real 0.
- **Several releases compete as they would in a search.** `simulate_quality` returns each one's verdict and what decided against it. Releases that tie on quality and score are split on seeders, then size, so an absent one is listed in `missing` there too. It judges releases only: relevance to the title, past failures and the preference for season packs belong to acquisition.
- **Drafts.** Both tools accept an unsaved rule or profile in place of, or added to, the saved ones. A draft gets the checks a save would run, except that its "Save to" folder isn't looked up on disk: simulating is a read, and a read mustn't probe the server's folders. The result says the folder is unchecked.
- **What a draft is.** The whole entity, in the fields a save takes, plus an `id` when it would replace a saved one. `simulate_routing` takes a `rule`, with an optional `position` so an order can be tried before it is set; without one, a new rule is last, where a save puts it. `simulate_quality` takes a `profile` in place of `profileId`, and a `customFormat` for whichever profile is used, with the `weight` that profile would give it.
- **Previewing isn't enforced.** Write tools' descriptions tell the agent to simulate first. Arrflix doesn't refuse a write that wasn't simulated, as it doesn't in the app.

A test runs the same release through the simulation and through acquisition's decision, and expects one verdict.

## Changing the rules

- **Only rules.** Quality profiles, custom formats, tier bindings, routing rules and name templates. Downloaders, libraries, users and credentials have no write tools.
- **Same service methods as the app**, so the same validation and the same activity events.
- **Every write returns its `batchId`**, and what it changed. The agent passes it to its next write to add to the same batch, so six edits made for one reason are one batch. The server is stateless, so the id travels with the call. Only the token that started a batch may add to it, not after it has been undone, and never to an undo's own batch. A write that changes nothing and joins no batch returns a null `batchId`.
- **The result lists every change**, cascades included, with the fields that differ. An update replaces the entity whole, so this is how the agent notices a field it dropped.
- **An unknown id is NotFound**, deletes included, with the tool that lists the right ones. The services' deletes accept any id, so the tools check first.
- **`undo_changes`** takes a batch id and reverses it, all or nothing. [Activity](../audit/README.md#undo) defines how. An agent may undo any batch of rule changes, including one made in the app.

## Results

- **Structured.** Every tool declares an output schema and returns `structuredContent`. The text content is the same JSON. No tool composes prose around data.
- **Names next to ids.** Every referenced entity comes back as `{id, name}` at least. `get_title` leaves out a want's profile and a download's downloader when the token can't read rules or downloaders, since REST wouldn't name them either.
- **Short by default.** Lists return identifying fields; a `detail` parameter asks for everything. Large lists page.
- **Secrets never appear.** Redaction happens in the service or model layer through the [config manifest](../config-manifest/README.md), never per tool. A tool that reads the whole configuration returns what any redacted snapshot would.
- **The whole configuration** is one tool, `get_configuration`, with an optional section filter: the entry point for "look over my setup".

## Errors

Two channels. A **protocol error** (JSON-RPC) is for a call that can't reach a tool: an unknown tool or method. The MCP SDK produces these. Everything else is a **tool result with `isError: true`**, which the model reads and can act on. Arguments that don't match the schema are a Validation result, and a service's error is mapped from the [error kind](../errors/README.md) in one function:

| Kind | What the result says |
| --- | --- |
| Validation | The detail and each field error. Field paths drop the `body.` prefix, so they match the tool's argument names, which therefore match the service's input names. |
| NotFound | What wasn't found and, for an id the agent passed, which tool finds the right one. |
| Conflict | The service's detail, which is written as the next step to take. |
| Forbidden | Which permission is missing, and which token preset carries it. Unlike REST, the key is named: the caller is an authenticated token holder, and knowing it is how the token gets fixed. |
| BadGateway | That an upstream failed, with which one and its message in `upstream_message`, and `retryable: true`. |
| Internal | A generic message and the request id that matches the log line. The detail stays hidden. |

`structuredContent` on an error is `{kind, detail, fields, retryable}`, plus `upstream_message` for BadGateway and `request_id` for Internal. A tool that runs out of time returns kind `timeout`. A test covers each kind's mapping.

## Long-running work

- **A tool finishes within 30 seconds**, enforced by a context deadline, or refuses.
- **Work that is a job in Arrflix is started, not awaited.** A tool that starts a search, scan or grab returns at once with the entity it created or touched (the want, the job). The agent follows it with the ordinary read tools. There is no generic task system: the handle is something the operator would recognise.
- **Tools that call indexers directly** give each indexer its own timeout and return what came back, with which indexers answered.
- MCP's experimental deferred results and progress notifications aren't used. Client support is uneven, and adding them later changes no tool's result.

## Untrusted text

Release names, indexer data, TMDB text, file names, upstream messages, and text other users typed can all carry instructions aimed at the agent.

- **Fields, not prose.** External text appears only as the value of a named field, never inside Arrflix's own summaries, explanations or error details. Those are built from templates.
- **An `Untrusted` string type** marks such fields in code. The output schema generated from it labels each one as third-party data, in `title`, because a field's own `description` replaces its type's. An evaluated condition tree carries the same label as a whole, since it holds the values it compared.
- **Length caps.** Overviews are truncated; release and file names are capped.
- **Labelling reduces prompt injection; it can't prevent it.** What holds is the rest of the design: scoped tokens, write tools limited to the rules, destructive tools annotated so clients confirm them, and every change recorded with a before snapshot so it can be seen and reversed.

A test passes a release named like an injection through each tool that returns releases, and asserts it appears only in its untrusted field.

## Attribution

Every change a tool makes is an [activity](../audit/README.md) event, attributed as "Kyle · via Claude (MCP)": the actor, the token's name as the credential label, the `mcp` door, and the client. The tool's name isn't recorded: the event kind already says what changed, and stored history shouldn't depend on tool names.

## Open questions

- **Resources, prompts and skills.** Not in V1. The likely first is an "audit my setup" skill, served through MCP's [skills extension](https://modelcontextprotocol.io/seps/2640-skills-extension), which is built on resources. Nothing here prevents it.
- **Which environment facts an agent may change** (downloaders, libraries, path mappings), and when.

## Doc neighbors

- [Users](../../modules/users/README.md): API tokens, presets, permission keys, the REST gate.
- [Activity](../audit/README.md): how changes are attributed, recorded, grouped and undone.
- [Config manifest](../config-manifest/README.md): what configuration is, and which fields are secret.
- [Facts and decisions](../facts-and-decisions/README.md): why no permission or setting exists only for MCP.
- [Errors](../errors/README.md): the error kinds tool results map from.
