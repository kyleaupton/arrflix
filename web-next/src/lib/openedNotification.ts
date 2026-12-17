// Where a tapped notification leads, passed from the service worker to the app.
// It is written down because iOS starts a closed app at its home page, whatever
// address the worker asks for, and a message to a page still loading gets lost.

const CACHE = 'opened-notification'
const KEY = '/opened-notification'
// Long enough for a slow start. One never picked up shouldn't redirect a later visit.
const MAX_AGE_MS = 60_000

/** Worker to page: an address is waiting to be taken. */
export const OPENED = 'opened-notification'

export async function leaveOpened(path: string): Promise<void> {
  const cache = await caches.open(CACHE)
  await cache.put(KEY, Response.json({ path, at: Date.now() }))
}

/** Returns the waiting address, once. */
export async function takeOpened(): Promise<string | undefined> {
  const cache = await caches.open(CACHE)
  const stored = await cache.match(KEY)
  // Only the caller that deletes it may use it.
  if (!stored || !(await cache.delete(KEY))) return
  const { path, at } = (await stored.json()) as { path: string; at: number }
  return Date.now() - at < MAX_AGE_MS ? path : undefined
}
