import { onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { loadPage, reloadPage } from '@/lib/pageLoad'
import { OPENED, takeOpened } from '@/lib/openedNotification'
import { TAKE_OVER } from '@/lib/takeOver'

const CHECK_INTERVAL_MS = 60 * 60 * 1000

/**
 * Registers the service worker, offers a new version when one is ready, and
 * opens the page of a tapped notification.
 */
export function useServiceWorker(): void {
  // Vite's dev server has no worker to serve.
  if (import.meta.env.MODE === 'development' || !('serviceWorker' in navigator)) return
  const workers = navigator.serviceWorker
  const router = useRouter()
  const toast = useToast()

  let accepted = false
  // Another window accepted a new version, whose worker no longer has this one's files.
  let outdated = false
  let controlled = workers.controller !== null

  function offer(registration: ServiceWorkerRegistration) {
    toast.add({
      id: 'new-version',
      title: 'A new version is ready',
      duration: 0,
      actions: [
        {
          label: 'Reload',
          color: 'neutral',
          variant: 'soft',
          onClick: () => {
            accepted = true
            if (registration.waiting) registration.waiting.postMessage(TAKE_OVER)
            else reloadPage()
          },
        },
      ],
    })
  }

  function watchForUpdates(registration: ServiceWorkerRegistration) {
    // With no active worker, the one installing is the first and replaces nothing.
    const offerIfWaiting = () => {
      if (registration.waiting && registration.active) offer(registration)
    }
    offerIfWaiting()
    registration.addEventListener('updatefound', () => {
      registration.installing?.addEventListener('statechange', offerIfWaiting)
    })

    // Browsers look for a new version when a page loads, and an installed app can
    // stay open for weeks without loading one.
    const check = () => {
      if (document.visibilityState !== 'visible') return
      registration.update().catch(() => {})
    }
    setInterval(check, CHECK_INTERVAL_MS)
    document.addEventListener('visibilitychange', check)
  }

  workers.addEventListener('controllerchange', () => {
    if (accepted) reloadPage()
    else if (controlled) outdated = true
    controlled = true
  })

  // Moves to the new version at a moment that loses nothing typed. Never settles:
  // the page is on its way out.
  router.beforeEach((to) => {
    if (!outdated) return
    loadPage(to.fullPath)
    return new Promise<never>(() => {})
  })

  async function goToOpened() {
    const path = await takeOpened()
    if (path) void router.push(path)
  }
  workers.addEventListener('message', ({ data }) => {
    if (data === OPENED) void goToOpened()
  })
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') void goToOpened()
  })
  void goToOpened()

  onMounted(async () => {
    try {
      watchForUpdates(await workers.register('/sw.js'))
    } catch (err) {
      console.warn('The service worker could not be registered', err)
    }
  })
}
