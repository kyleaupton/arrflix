---
status: v1
---

# Path-mapping — one folder, many vantage points

> **Beyond what's built:** built are per-downloader mappings (`path_mapping`), the pure resolver and check (`backend/internal/pathmapping`), boundary 1 (import resolves the downloader's path and fails visibly when Arrflix finds nothing there), boundary 2 (a grab whose routing sets a save location sends it as `SavePath`, translated through the chosen downloader's mappings), and the check in the downloader dialog and on the downloader list (`downloaders-path-check`, `downloaders-path-checks`). V1's slice is defined in [V1.md](../../V1.md#path-mapping). Boundaries 3–4 and media-server mappings are deferred with the V1.1 Plex work.

Arrflix's filesystem is the **canonical reference frame**: a want reaches `available` when Arrflix verifies the file _on its own disk_ ([acquisition](../acquisition/README.md#media-server-propagation-decoupled-from-available)). Every other actor — each [downloader](../downloaders/README.md), later each [media server](../media-server/README.md) — may see the same bytes at a different path, because containers mount the same storage at different places. This spec defines how Arrflix translates between an actor's paths and its own, and how it checks that the translation is right.

## TL;DR

- A **path mapping** is a pair: a path as the downloader reports it, and the path where Arrflix sees the same folder (`/downloads` → `/data/torrents`). Each downloader has a list of them, edited and saved with the downloader.
- **Most installs need none.** When the downloader and Arrflix mount storage at the same paths (the shared `/data` layout), an empty list means "use the downloader's paths unchanged".
- Translation is **longest-prefix on whole path segments**, in both directions. `/downloads/tv` beats `/downloads`; `/downloads2` never matches `/downloads`.
- **One check answers one question: can Arrflix see this downloader's downloads?** It looks for evidence and gives one of four answers — _confirmed_, _likely_, _not visible_, or _unavailable_ when it couldn't run. Every answer names the file or folder and both paths.
- The check runs in the downloader dialog before saving and when the downloader list loads. Saving while the answer is _not visible_ asks "Save anyway"; the list row then keeps a warning until it's fixed. Warn, never block.
- When the answer is _confirmed_ or _likely_, the dialog also says, per library, whether imports will **hardlink or copy**.
- Mappings are a fact about where the downloader's storage is, so they live on the downloader (see [facts and decisions](../../patterns/facts-and-decisions/README.md)). Where a grab is _saved_ is a decision, owned by routing (boundary 2).

## Why a list on each connection

Sonarr and Radarr ask for "remote path mappings" keyed by host. An earlier design here modelled shared **volumes** that every actor aliased, on the reasoning that one storage location is shared by Arrflix, a downloader and a media server. That model was right about the storage and wrong about the job: an operator setting up a downloader thinks "qBittorrent calls it `/downloads`, I call it `/data/torrents`", not "which shared location is this an alias of". The volume page asked them to learn a new noun before they could save a downloader.

A list on each connection says the same thing in the operator's words, sits next to the connection it describes, and is checked in the same dialog. A future media server gets its own list of the same shape. Nothing is lost: two actors that see the same folder simply each have a row naming it.

## The model

### What a mapping owns

A `path_mapping` row is `{ downloader, downloader_path, arrflix_path }`.

- Both paths are absolute. They are cleaned before saving (`/data/torrents/` → `/data/torrents`).
- `downloader_path` is unique within one downloader. Two rows with the same Arrflix path are allowed (two downloader folders that are one folder to Arrflix).
- Whether `arrflix_path` exists is **reported**, not enforced: the dialog flags a row whose Arrflix folder Arrflix can't see, and saving still works. Storage that isn't mounted yet is a legitimate state during setup.
- Rows are replaced as a set when the downloader saves, and deleted with the downloader.

### The resolver

```
ToCanonical(downloaderPath)  → (arrflixPath, mapping used | none)
FromCanonical(arrflixPath)   → (downloaderPath, mapping used | none)
```

Both pick the mapping with the **longest matching prefix**, matched on whole segments. With no match the path passes through unchanged — that is what makes the shared-mount case need no configuration. The resolver is pure and lives in `internal/pathmapping`; the service builds it from the downloader's saved (or draft) rows.

### The four boundaries

| # | Boundary | Call | Example |
| - | -------- | ---- | ------- |
| 1 | Downloader → Arrflix (import) | `ToCanonical(content_path)` | `/downloads/X/X.mkv` → `/data/torrents/X/X.mkv`, then hardlink into `/data/movies/…` |
| 2 | Arrflix → downloader (`SavePath`) | `FromCanonical(save_dir)` | `/data/torrents/movies` → `/downloads/movies`, set as [`AddRequest.SavePath`](../downloaders/README.md#addrequest-shape). `save_dir` is routing's [`save_to`](../routing/README.md#actions) action; unset sends no save path. |
| 3 | Media server → Arrflix (correlation) | the server's own `ToCanonical` | `/media/movies/X (2024)/X.mkv` → `/data/movies/X (2024)/X.mkv` |
| 4 | Arrflix → media server (targeted refresh) | the server's own `FromCanonical` | `/data/movies/X (2024)` → `/media/movies/X (2024)` |

Boundaries 3–4 replace the [media-server spec](../media-server/README.md#correlation-mapping-a-server-item-back-to-our-file)'s per-`(library, server)` override with the same list, on the media-server connection.

## The check

One question per downloader: **can Arrflix see this downloader's downloads?** The downloader reports where its items are; Arrflix translates each path and looks. The downloader can't report inode numbers, so Arrflix can't _prove_ two paths are one file; it collects evidence instead, strongest first.

1. **Downloads Arrflix added.** Arrflix knows which items it grabbed (their external IDs are on `download_job`). It checks up to the 5 most recent finished ones. If any of these is missing, or present at a different size, the answer is **not visible** and names that item — Arrflix will need to import it.
2. **Other finished downloads.** Up to 20 recent finished items, newest first. These count only when found: a user's unrelated torrents on some other mount must not raise an alarm. Finding any (up to 3 are listed) with a matching size makes the answer **confirmed**.
3. **The save folder.** With nothing found to compare (a new downloader, an empty client), Arrflix asks for the downloader's default save folder and its free space, translates the folder, and compares. The folder missing is **not visible**. Free space that differs by more than max(1 GiB, 1%) means the folder is a different disk on each side, also **not visible**. Otherwise the answer is **likely**, with a note that the first finished download will confirm it.

**Unavailable** means the check couldn't run: the downloader is disabled or unreachable, or it reported neither items nor a save folder. It makes no claim either way.

Sizes are compared for single files only; a folder's size is the downloader's sum and isn't worth re-walking.

### Where the check shows

- **The downloader dialog** checks the draft — unsaved URL, credentials and mappings — when the dialog opens for an existing downloader, after a successful Test Connection, shortly after the mappings change, and once more on Save. It shows the headline, the evidence sentence, a warning on any mapping row whose Arrflix folder doesn't exist, and the per-library hardlink verdict.
- **Saving while the answer is _not visible_** asks "Imports from X will fail until Arrflix can see its downloads. Save anyway?"
- **The downloader list** runs the check for every enabled downloader when it loads, and marks a _not visible_ row with "⚠ Can't see downloads"; its tooltip is the same sentence the dialog shows.
- **Import failures** use the same wording: "X has this file at …; Arrflix looked at … and found nothing. Fix the path mappings in X's settings."

The check runs on demand. Nothing about it is persisted, so there is no stale answer to clear. Folding it into the [connectivity-health](../../patterns/connectivity-health/README.md) probe, so the warning appears without opening the list, is a later step.

### Hardlink feasibility — the first-class output

Arrflix is hardlink-first, and hardlinks need one filesystem. When the check finds the downloader's folder (the first found download's folder, or the save folder), it compares that folder's device with each library root's: equal is **hardlink**, different is **copy** (twice the space, slower), and a root it can't stat is **unknown**. Import still works either way; this is a warning, never a gate.

This answers the **predictive, single-folder** question ("will imports from here link?"). The **retrospective** question — what is currently linked to what — is the [hardlinks](../hardlinks/README.md) reference graph, which reads the same device facts rather than reimplementing them.

## Edge cases

- **Shared mount** — no mappings, every path passes through, the check confirms. Nothing to configure.
- **Path outside every mapping** — a torrent added by hand to `/tmp/foo` passes through unchanged; if Arrflix can't see it, the import fails visibly naming both paths, and fixing the mapping and retrying works without re-downloading.
- **Different disk after mapping** — the check reports copy for the affected libraries; imports copy. Warn, don't block.
- **Nested mappings** (`/downloads` and `/downloads/tv`) — longest prefix wins.
- **Windows downloader** — out of scope until one is supported; paths are POSIX.

## What path-mapping does NOT own

- **Where a grab is saved** — a decision, made by [routing](../routing/README.md) (boundary 2 only translates it).
- **The destination library and the rendered file path** — [libraries](../libraries/README.md), [name-templates](../name-templates/README.md).
- **Hardlink/copy mechanics** — the importer does the `link()` or copy; this spec supplies the verdict and the resolved path.
- **The downloader connection itself** — [downloaders](../downloaders/README.md). Mappings are part of its record.

## Interactions

| Neighbor | How it interacts |
| -------- | ---------------- |
| [Downloaders](../downloaders/README.md) | Mappings are saved with the downloader; the dialog runs the check on the draft. |
| [Importer](../importer/README.md) | Resolves the downloader's reported path (boundary 1) on every attempt and records the mapping used. |
| [Acquisition](../acquisition/README.md) / [Routing](../routing/README.md) | Routing decides the save location; acquisition translates it into the downloader's frame (boundary 2). |
| [Media-server](../media-server/README.md) | Gets its own list, for boundaries 3–4. |
| [Libraries](../libraries/README.md) | Library roots are compared against the downloader's folder for the hardlink verdict. |
| [Hardlinks](../hardlinks/README.md) | Shares the device facts; owns the retrospective graph. |
| [Errors](../../patterns/errors/README.md) | An unresolvable path at import is a retryable error naming both paths. |
| [Users](../users/README.md) | Editing mappings and checking draft ones needs `admin.downloaders.manage`, like the rest of the downloader; checking the saved downloaders' paths needs `admin.downloaders.read`. |

## Tables

- **`path_mapping`** — `{ id, downloader_id → downloader ON DELETE CASCADE, downloader_path, arrflix_path, created_at }`, unique on `(downloader_id, downloader_path)`.

**Referenced:** `downloader`; `download_job.downloader_external_id` (which items Arrflix added); `library.root_path`.

## Open questions

1. **Auto-proposing a mapping.** When the check fails, Arrflix could look for the missing file under its own roots by name and size and offer the prefix swap. Useful; not needed for V1. *Frozen — beyond V1.*
2. **Health integration.** Run the check from the connectivity-health worker so a broken mapping surfaces without visiting Settings. Lean: yes, once that worker covers downloaders. *Frozen — beyond V1.*
3. **Usenet clients.** They report a completed-download path per item like torrent clients do, so the same check should apply; confirm when the first one lands.
4. **Multi-root libraries** ([libraries OQ#1](../libraries/README.md#open-questions)) make the hardlink verdict per root rather than per library. *Frozen — beyond V1.*
5. **Where the device probe runs.** The dialog/list check and import time read the same helper, and nothing is persisted. **Decided.**

## Doc neighbors

- [Facts and decisions](../../patterns/facts-and-decisions/README.md) — why mappings sit on the connection and the save location is a rule.
- [Downloaders](../downloaders/README.md) — the dialog the mappings and the check live in.
- [Importer](../importer/README.md) — boundary 1.
- [Routing](../routing/README.md) — owns the save-location decision behind boundary 2.
- [Media-server](../media-server/README.md) — boundaries 3–4.
- [Hardlinks](../hardlinks/README.md) — the retrospective side of the hardlink verdict.
