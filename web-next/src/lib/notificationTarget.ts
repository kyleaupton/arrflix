/** The title a notification is about, as the server sends it. */
export interface NotificationMedia {
  tmdbId?: number
  type?: string
}

/**
 * The page a notification opens. The server sends what happened and to which
 * title rather than an address, so addresses stay with the router. Shared by the
 * service worker and the app's own list.
 */
export function notificationTarget(event?: string, media?: NotificationMedia | null): string {
  if (event === 'request.pending') return '/requests?tab=queue'
  if (event === 'request.approved' || event === 'request.denied') return '/requests'
  if (!media?.tmdbId) return '/'
  return media.type === 'series' ? `/series/${media.tmdbId}` : `/movie/${media.tmdbId}`
}
