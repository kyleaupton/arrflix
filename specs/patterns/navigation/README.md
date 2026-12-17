---
status: as-built
---

# Navigation & information architecture

> **Beyond what's built:** every ＋ item in §Settings layout, the Calendar, and the link from Settings → Libraries to Matching describe unbuilt design.
>
> **Two apps:** this describes `web-next/`. The frozen `web/` still has one top bar for everyone, with Matching and Settings in its avatar menu.

This is the spec for how arrflix's frontend is organized: where each screen lives, why,
and the rules that keep new features from accreting into the wrong place. It is a
design-time document — read it before adding a new page or settings area.

## TL;DR

- The same pages sit in **one of two frames**. An operator gets a sidebar, a requester a top bar. On a
  phone both get bottom tabs. **A page never knows which frame it is in.**
- The app has **four spaces**. Every screen belongs to exactly one, and the space decides where its link goes.

  | Space | Mental model | Operator | Requester |
  | --- | --- | --- | --- |
  | **Browse** | "What's in / could be in my collection" | Sidebar, top group | Top bar |
  | **Activity** | "What needs attention / is happening now" | Sidebar, Activity group | Requests in the top bar |
  | **Settings** | "How the system behaves" | Sidebar, then its own list | Account menu, if they can open any of it |
  | **Account** | "My personal stuff" | Account menu | Account menu |

- The line between **Account** and **Settings** is the line between *personal preferences* and *system
  configuration*. Arrflix is **multi-user with real roles**, so this split is **strict and
  permission-gated**, not cosmetic.
- **Settings is a grouped list beside the page**, not horizontal tabs. Horizontal tabs are reserved for
  **sub-sections within a single settings page** (the Quality Profiles pattern).
- **Matching is its own page**, and its link shows only while files are waiting.
- A feature that connects to an external service (Plex, Jellyfin, TMDB, OpenSubtitles, notification
  channels) gets its own settings page, never a corner of the General page.

## Why this exists

Settings has nine areas, at least six more are planned (Hygiene, Path Mapping, Requests config, Media
Servers, plus the rest of the Integrations group), and one page (Quality Profiles) needs a second
level of tabs. A flat horizontal tab bar does not
survive that growth, and ad-hoc decisions about "is this a top-level page or a settings tab or an
avatar-menu item" produce an inconsistent app. The four-spaces model is the rule that makes those
decisions mechanical instead of case-by-case.

## The two frames

Which frame a user gets follows their perspective (`/auth/me`), which comes from their role and grants
nothing. Which links are in it follows their permissions.

**Operator.** Someone who moves between queues, downloads and settings all day. The page sits in a raised
panel beside the sidebar and scrolls inside it, so the panel's edges and the gap around it stay in view.

```
┌──────────────┬─────────────────────────────┐
│ Arrflix   🔔 │                             │
│              │                             │
│ Search       │                             │
│ Home         │                             │
│ Library      │            page             │
│              │                             │
│ Activity     │                             │
│ Requests   3 │                             │
│ Downloads  1 │                             │
│ Matching  12 │                             │
│              │                             │
│ Settings     │                             │
│              │                             │
│ (J) Jane     │                             │
└──────────────┴─────────────────────────────┘
```

**Requester.** Someone with a few places to go, who is there for the artwork. The bar lies over the page,
so a title's artwork runs to the top edge. It turns solid once the page scrolls.

```
Arrflix   Home   Library   Requests                                  🔍  🔔  (J)
```

Anything else a requester may open (Downloads, Matching, Settings) is in the account menu.

**Phone, both roles.** Bottom tabs for Home, Search, Requests and More. More holds the rest of what that
user can open, with the account and Sign out.

### Rules for links

- **A link's permission is its route's.** Links are hidden by reading `meta.requires` off the route they
  lead to, which is what the route guard reads too. A link is never the only protection, and neither is
  the guard: the API is fail-closed on the same keys.
- **No greyed-out links.** A feature that doesn't exist yet isn't shown. In development, a page that isn't
  built yet opens a placeholder; a production build hides its link.
- **The current place is always marked**, including on pages below it. A page whose address isn't below its
  link names the link in `meta.place`: a title marks Library.
- **A count is work waiting for a person**: requests to decide, downloads that failed and weren't retried,
  files to match. Progress is not a count. Counts update live from realtime events. Unread notifications
  are polled, because nothing announces them yet.

### Rules for pages

- A page sizes itself by its own width (`@container` on the frame's `main`), never by the window's.
- A page with artwork sets `meta.artwork`. It then starts at the very top, and keeps its text below
  `--page-top`, the height of whatever the frame lays over it.

## The four spaces

### Browse

The collection-consumption experience. Stateless to look at; you're reading, not deciding.

- Home (`/`), Library (`/library`), Search (`/search`, also ⌘K), media detail (`/movie/:id`,
  `/series/:id`, `/person/:id`).

### Activity

Time-sensitive things you *check* and *act on*. These are activities, not configuration — you don't
"set up" your downloads, you watch them.

- **Requests** (`/requests`) — the viewer's own requests, plus the **approve/reject review queue**
  for approvers. Needs `requests.view.own`. Counts pending requests for holders of `requests.view.any`.
- **Downloads** (`/downloads`) — live acquisition status. Needs `jobs.read`.
- **Matching** (`/matching`) — files whose title is unknown or uncertain. Needs `hygiene.read`.
- **Calendar** — upcoming releases and episodes. Everyone. **Unbuilt.**

> **Three faces of "requests" — keep them straight.** (1) *Submitting* a request happens inline from a
> detail/search page (Browse). (2) The *approval queue* is an Activity page (this section). (3) *Request
> configuration* — quotas, auto-approve rules — is a setting. Same word, three spaces.

#### Matching keeps its own page

Matching is mostly used once, after a library is first imported. A permanent link would be dead weight, and
folding it into Settings → Libraries would bury the one time it matters. So it is a page of its own whose
link appears when a file is waiting and goes away when none are. It also stays while the user is on the
page, so the last match doesn't remove the place they are in.

### Settings

System-wide configuration. See [Settings layout](#settings-layout).

### Account

Strictly *this user's own* stuff. Every signed-in user has Preferences and Sign out, whatever their role.

Preferences (`/preferences`) is a section like Settings, with Notifications, Devices, Access tokens
(`api_tokens.manage.own`) and Developer. **Users** is system configuration, so it lives in Settings.

## Settings layout

A **grouped list**. The two-level system is:

- **List = which settings page.** Links are organized into labeled groups.
- **Horizontal tabs = facets of one page.** Used only inside a page that has genuine sub-sections
  (e.g. Quality Profiles → Profiles / Tiers / Custom Formats).

Where the list goes depends on the frame. In the sidebar it replaces the app's links, with a way back to
the page it was opened from. Under the top bar it sits beside the page. On a phone `/settings` is the list
itself, and each page has a way back to it. On wider screens `/settings` opens the first page the user may
see. Preferences works the same way.

Never use horizontal tabs as the top-level settings switcher again, and never nest a third level —
if a page needs more than one tab row, it's two pages.

After Workspace, groups follow the **acquisition lifecycle**, not a generic "management" bucket. The
load-bearing distinction is **Finding releases** (decide *what release* to grab) vs **After the grab**
(decide *where it lands and how*). Routing dispatches a chosen release to a downloader, a name template and
a library, so those three sit with it.

Each page needs the permission its own reads need, not one permission for all of settings:

| Group | Page | Permission |
| --- | --- | --- |
| **Workspace** | General | `admin.settings.read` |
| | Users | `admin.users.manage` |
| | Email | `admin.settings.read` |
| | Requests ＋ (quotas, auto-approve rules) | |
| **Finding releases** | Indexers | `admin.indexers.read` |
| | Quality profiles | `admin.rules.read` |
| **After the grab** | Routing | `admin.rules.read` |
| | Downloaders | `admin.downloaders.read` |
| | Name templates | `admin.rules.read` |
| | Libraries | `library.write`, because everyone can read libraries |
| **Maintenance** ＋ | Hygiene ＋ | |
| **Integrations** ＋ | Media servers ＋, Metadata ＋, Subtitles ＋, Notifications ＋ | |

### Placement rules

- **Group along the lifecycle, not by a generic noun.** A "Media Management" catch-all re-scatters
  finding releases and what follows the grab across two boxes (e.g. Quality Profiles drifting away from Indexers,
  Downloaders away from Routing). Each lifecycle phase is one group.
- **General is for instance-level preferences, not connections.** Anything with credentials and a
  "test connection" affordance gets its own page. Do not tuck a single connection onto General because it
  feels small.
- **Integrations is a group, not a page.** Each connected service is its own page with its own form. Email
  joins the group when it has company.
- New settings areas slot into the phase they belong to. A genuinely new function gets a new group,
  not a new top-level scatter.

## Notifications span two spaces — design both up front

Notifications are the canonical example of the split, and the easiest to get wrong:

- **Connections** — "here is our Discord webhook / SMTP server" → **Settings** (admin).
  SMTP is Email (`/settings/email`); other channels are planned under Integrations.
- **Preferences** — "email *me* when *my* request is approved" → **Account → Preferences →
  Notifications** (`/preferences/notifications`, per-user).

Build both seams from the start; retrofitting the per-user side later is painful.

## The installed app

There is no native app. On a phone people install the web app to the home screen, which has no address
bar, no reload button and no tabs to fall back on.

- **It opens from the phone's cache.** With no network it still opens, and says it can't reach the
  server. API responses are never cached.
- **A new version waits to be accepted.** The app offers it and reloads only then. Another open window
  moves over when it next changes page.
- **A tapped notification opens its page** in the window that is already open, without reloading it.
- **Nothing sits under the notch, the status bar or the home bar**, in either orientation. The frame
  insets every page. Artwork runs to the edges and its text stays inside them.
- **A sheet stays clear of the keyboard**, with the field in use in view. The page behind it doesn't move.
- **Every address leads somewhere.** One with no page says so and links Home.

## Implementation notes (non-binding)

- `components/frame/AppFrame.vue` holds both frames and the phone's tabs. The page stays in one `main`
  element across all of them, so resizing or rotating never remounts it.
- `lib/navigation.ts` lists the links, `composables/useNavigation.ts` decides which show and which is
  current, and `composables/useWaitingCounts.ts` reads the counts.
- `sw.ts` is the service worker and `composables/useServiceWorker.ts` the app's side of it.
  `lib/notificationTarget.ts` maps a notification to its page.
- `composables/useVisibleArea.ts` publishes the space the keyboard leaves, as `--visible-height` and
  `--keyboard`. `--screen` is the height of the whole screen.
- The frame sets `--page-top`, `--page-right`, `--page-bottom` and `--page-left`, the space a page leaves
  free around it.
- The router restores the window's scroll position. `router/scroll.ts` does the same for the operator's
  panel.

## Open questions

Not yet decided; resolve before building the affected area:

- Exact role taxonomy beyond admin / regular user (e.g. a "request-only" role, per-library scoping).
- Whether Calendar is admin/power or truly everyone (assumed everyone here).
- Account "Preferences" page internal layout (profile vs notifications vs UI prefs as tabs or sections).
