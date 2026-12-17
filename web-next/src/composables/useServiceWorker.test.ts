import { beforeEach, expect, onTestFinished, test, vi } from 'vitest'
import { screen, waitFor } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { refreshAccessToken } from '@/lib/authRefresh'
import { loadPage, reloadPage } from '@/lib/pageLoad'
import { leaveOpened, OPENED } from '@/lib/openedNotification'
import { TAKE_OVER } from '@/lib/takeOver'
import { bootApp, serveSession } from '@/test/app'
import { fakeCaches } from '@/test/caches'
import { serveEventStream } from '@/test/realtime'

vi.mock('@/lib/pageLoad')

class FakeWorker extends EventTarget {
  postMessage = vi.fn()
}

/** Stands in for the browser's service workers, which jsdom doesn't have. */
function fakeWorkers(state: { active?: boolean; waiting?: boolean } = {}) {
  const registration = Object.assign(new EventTarget(), {
    active: state.active ? new FakeWorker() : null,
    waiting: state.waiting ? new FakeWorker() : null,
    installing: null as FakeWorker | null,
    update: vi.fn(async () => {}),
  })
  const container = Object.assign(new EventTarget(), {
    controller: registration.active,
    register: vi.fn(async () => registration),
  })
  Object.defineProperty(navigator, 'serviceWorker', { value: container, configurable: true })
  onTestFinished(() => void Reflect.deleteProperty(navigator, 'serviceWorker'))

  return {
    registration,
    container,
    /** Downloads a version, which then waits. */
    install() {
      const worker = new FakeWorker()
      registration.installing = worker
      registration.dispatchEvent(new Event('updatefound'))
      registration.installing = null
      registration.waiting = worker
      worker.dispatchEvent(new Event('statechange'))
      return worker
    },
    takeOver() {
      container.dispatchEvent(new Event('controllerchange'))
    },
  }
}

const page = { path: '/page', component: { render: () => 'A page' } }

beforeEach(() => {
  fakeCaches()
  vi.mocked(reloadPage).mockClear()
  vi.mocked(loadPage).mockClear()
  serveSession({ signedIn: true })
  serveEventStream()
})

test('a new version is offered, and the app reloads only once it is accepted', async () => {
  const workers = fakeWorkers({ active: true })
  await bootApp()
  await screen.findByText('member')
  expect(screen.queryByRole('button', { name: 'Reload' })).not.toBeInTheDocument()

  const worker = workers.install()
  const reload = await screen.findByRole('button', { name: 'Reload' })
  expect(worker.postMessage).not.toHaveBeenCalled()

  await userEvent.click(reload)
  expect(worker.postMessage).toHaveBeenCalledWith(TAKE_OVER)
  expect(reloadPage).not.toHaveBeenCalled()

  workers.takeOver()
  expect(reloadPage).toHaveBeenCalledOnce()
})

test('a version that was already waiting is offered when the app opens', async () => {
  fakeWorkers({ active: true, waiting: true })
  await bootApp()
  expect(await screen.findByRole('button', { name: 'Reload' })).toBeInTheDocument()
})

test('the first install offers nothing and reloads nothing', async () => {
  const workers = fakeWorkers()
  const { router } = await bootApp('/', [page])
  await screen.findByText('member')
  await waitFor(() => expect(workers.container.register).toHaveBeenCalled())

  workers.install()
  workers.takeOver()
  await router.push('/page')

  expect(await screen.findByText('A page')).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Reload' })).not.toBeInTheDocument()
  expect(reloadPage).not.toHaveBeenCalled()
  expect(loadPage).not.toHaveBeenCalled()
})

test('a version accepted in another window arrives here with the next page', async () => {
  const workers = fakeWorkers({ active: true })
  const { router } = await bootApp('/', [page])
  await screen.findByText('member')

  workers.takeOver()
  expect(reloadPage).not.toHaveBeenCalled()

  void router.push('/page?tab=2')
  await waitFor(() => expect(loadPage).toHaveBeenCalledWith('/page?tab=2'))
})

test('coming back to the app looks for a new version', async () => {
  const workers = fakeWorkers({ active: true })
  await bootApp()
  await screen.findByText('member')
  document.dispatchEvent(new Event('visibilitychange'))
  expect(workers.registration.update).toHaveBeenCalled()
  // Coming back also refreshes the session, which must not run on into the next test.
  await refreshAccessToken()
})

test('a tapped notification opens its page without reloading the app', async () => {
  const workers = fakeWorkers({ active: true })
  const { router } = await bootApp('/', [page])
  await screen.findByText('member')

  await leaveOpened('/page?tab=queue')
  workers.container.dispatchEvent(new MessageEvent('message', { data: OPENED }))

  expect(await screen.findByText('A page')).toBeInTheDocument()
  expect(router.currentRoute.value.fullPath).toBe('/page?tab=queue')
})

test('an app started by a notification opens its page, not home', async () => {
  fakeWorkers({ active: true })
  await leaveOpened('/page?tab=queue')
  const { router } = await bootApp('/', [page])

  expect(await screen.findByText('A page')).toBeInTheDocument()
  expect(router.currentRoute.value.fullPath).toBe('/page?tab=queue')
})
