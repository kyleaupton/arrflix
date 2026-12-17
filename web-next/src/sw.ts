// The service worker: opens the app from the phone's cache, and shows push
// messages. Type-checked by tsconfig.worker.json.
import {
  cleanupOutdatedCaches,
  createHandlerBoundToURL,
  precacheAndRoute,
  type PrecacheEntry,
} from 'workbox-precaching'
import { NavigationRoute, registerRoute } from 'workbox-routing'
import { clientsClaim } from 'workbox-core'
import { notificationTarget, type NotificationMedia } from './lib/notificationTarget'
import { openApp } from './lib/openApp'
import { TAKE_OVER } from './lib/takeOver'

declare let self: ServiceWorkerGlobalScope & {
  __WB_MANIFEST: Array<PrecacheEntry | string>
}

cleanupOutdatedCaches()
precacheAndRoute(self.__WB_MANIFEST)

// Every page is the same HTML, except the paths the server answers. Nothing else
// is cached: API requests always go to the network.
registerRoute(
  new NavigationRoute(createHandlerBoundToURL('index.html'), {
    denylist: [/^\/api\//, /^\/mcp$/, /^\/\.well-known\//],
  }),
)

// A new version waits until the user accepts it (composables/useServiceWorker.ts).
self.addEventListener('message', (event) => {
  if (event.data === TAKE_OVER) void self.skipWaiting()
})
clientsClaim()

// Mirrors push.Message in the server.
interface PushMessage {
  title: string
  body: string
  tag?: string
  media?: NotificationMedia
  event?: string
}

self.addEventListener('push', (event) => {
  if (!event.data) return
  let message: PushMessage
  try {
    message = event.data.json()
  } catch {
    message = { title: 'Arrflix', body: event.data.text() }
  }
  event.waitUntil(
    self.registration.showNotification(message.title, {
      body: message.body,
      icon: '/pwa-192x192.png',
      badge: '/pwa-64x64.png',
      tag: message.tag,
      data: { path: notificationTarget(message.event, message.media) },
    }),
  )
})

self.addEventListener('notificationclick', (event) => {
  event.notification.close()
  event.waitUntil(openApp(self.clients, event.notification.data?.path ?? '/'))
})
