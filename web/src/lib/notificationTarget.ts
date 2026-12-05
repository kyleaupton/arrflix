// The title a notification is about, as the backend embeds it (MediaRef): the
// app's media routes are keyed by TMDB id and type.
export interface NotificationMedia {
  tmdbId?: number
  type?: string
}

// The app path a notification opens, shared by the service worker (push tap)
// and the bell (in-app tap) so both land in the same place. The backend sends
// the event type and the title's identity rather than a URL, so route shapes
// live here alongside the router that defines them. Request-review events open
// the requests page (a pending one, the review queue); anything else with media
// opens the title, and anything without — a test send — opens the root.
export function notificationTarget(event?: string, media?: NotificationMedia | null): string {
  if (event === 'request.pending') return '/requests?tab=queue'
  if (event === 'request.approved' || event === 'request.denied') return '/requests'
  if (!media?.tmdbId) return '/'
  return media.type === 'series' ? `/series/${media.tmdbId}` : `/movie/${media.tmdbId}`
}
