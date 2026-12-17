/**
 * The five looks a status can have, each with one colour:
 * ready (it's here), working (in progress, nothing to do), stuck (waiting on a
 * person or taking too long), waiting (nothing is happening, and that's fine)
 * and failed (it gave up).
 */
export type StatusTone = 'ready' | 'working' | 'stuck' | 'waiting' | 'failed'

/** The states the API sends (`internal/titlestatus`), which types them as a plain string. */
export type TitleState =
  | 'not_requested'
  | 'unreleased'
  | 'awaiting_approval'
  | 'denied'
  | 'searching'
  | 'needs_pick'
  | 'proposed'
  | 'downloading'
  | 'importing'
  | 'available'
  | 'partially_available'
  | 'unavailable'
  | 'canceled'

export interface StatusLook {
  label: string
  icon: string
  tone: StatusTone
}

export const TITLE_STATUS: Record<TitleState, StatusLook> = {
  available: { label: 'Ready to watch', icon: 'i-lucide-check', tone: 'ready' },
  partially_available: { label: 'Partly ready', icon: 'i-lucide-check', tone: 'ready' },
  searching: { label: 'Searching', icon: 'i-lucide-search', tone: 'working' },
  downloading: { label: 'Downloading', icon: 'i-lucide-arrow-down-to-line', tone: 'working' },
  importing: { label: 'Adding to library', icon: 'i-lucide-folder-input', tone: 'working' },
  awaiting_approval: { label: 'Awaiting approval', icon: 'i-lucide-clock', tone: 'stuck' },
  needs_pick: { label: 'Needs your pick', icon: 'i-lucide-hand', tone: 'stuck' },
  proposed: { label: 'Suggested', icon: 'i-lucide-sparkles', tone: 'stuck' },
  unreleased: { label: 'Not out yet', icon: 'i-lucide-calendar-clock', tone: 'waiting' },
  not_requested: { label: 'Not in your library', icon: 'i-lucide-circle-dashed', tone: 'waiting' },
  denied: { label: 'Declined', icon: 'i-lucide-thumbs-down', tone: 'waiting' },
  canceled: { label: 'Canceled', icon: 'i-lucide-circle-slash', tone: 'waiting' },
  unavailable: { label: "Couldn't find it", icon: 'i-lucide-circle-alert', tone: 'failed' },
}

const UNKNOWN: StatusLook = {
  label: 'Unknown',
  icon: 'i-lucide-circle-question-mark',
  tone: 'waiting',
}

/** Total: a state this app doesn't know yet still gets a label. */
export function titleStatus(state: string): StatusLook {
  return Object.hasOwn(TITLE_STATUS, state) ? TITLE_STATUS[state as TitleState] : UNKNOWN
}
