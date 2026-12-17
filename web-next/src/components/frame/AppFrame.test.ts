import { describe, expect, onTestFinished, test, vi } from 'vitest'
import { screen, waitFor, within } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import {
  handleDownloadJobsList,
  handleNotificationsUnreadCount,
  handleRequestsList,
  handleUnmatchedFilesList,
} from '@/client/msw.gen'
import type { DownloadJobWithSummary, MeResponse } from '@/client/types.gen'
import { installRealtime } from '@/realtime/bindings'
import { isConnected } from '@/realtime/connection'
import { bootApp, serveSession } from '@/test/app'
import { request, unmatchedFiles } from '@/test/fixtures'
import { serveEventStream } from '@/test/realtime'
import { server } from '@/test/server'

const OPERATOR_KEYS = [
  'library.read',
  'library.write',
  'requests.view.own',
  'requests.view.any',
  'jobs.read',
  'hygiene.read',
  'admin.settings.read',
  'admin.users.manage',
  'admin.rules.read',
  'admin.indexers.read',
  'admin.downloaders.read',
  'api_tokens.manage.own',
]

/** Opens the app signed in, as an operator with every key unless told otherwise. */
async function open(at: string, me: Partial<MeResponse> = {}) {
  serveSession({
    signedIn: true,
    me: { perspective: 'operator', permissions: OPERATOR_KEYS, ...me },
  })
  const stream = serveEventStream()
  const app = await bootApp(at)
  await screen.findByRole('main')
  return { ...app, stream }
}
const requester = (...permissions: string[]): Partial<MeResponse> => ({
  perspective: 'requester',
  permissions,
})

const nav = (name: string) => within(screen.getByRole('navigation', { name }))
const links = (name: string) =>
  nav(name)
    .queryAllByRole('link')
    .map((link) => link.textContent?.trim())
const job = (fields: Partial<DownloadJobWithSummary>) =>
  ({ previousJobId: '', importStatus: 'importing', ...fields }) as DownloadJobWithSummary

describe('which links a user sees', () => {
  test('an operator gets every place the app has', async () => {
    await open('/')
    expect(links('Main')).toEqual([
      'Search',
      'Home',
      'Library',
      'Requests',
      'Downloads',
      'Settings',
    ])
  })

  test('a requester gets theirs, and nothing they cannot open', async () => {
    await open('/', requester('library.read', 'requests.view.own'))
    expect(links('Main')).toEqual(['Home', 'Library', 'Requests'])

    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    const items = await screen.findAllByRole('menuitem')
    expect(items.map((item) => item.textContent?.trim())).toEqual(['Preferences', 'Sign out'])
  })

  test('someone who may only browse has no Requests', async () => {
    await open('/', requester('library.read'))
    expect(links('Main')).toEqual(['Home', 'Library'])
    expect(links('Tabs')).toEqual(['Home', 'Search'])
  })

  test('an extra permission adds its link without changing the frame', async () => {
    await open('/', requester('library.read', 'jobs.read', 'admin.rules.read'))
    await userEvent.click(screen.getByRole('button', { name: 'Account' }))
    expect(await screen.findByRole('menuitem', { name: 'Downloads' })).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Settings' })).toBeInTheDocument()
  })

  test("a phone's More holds what the tabs don't", async () => {
    await open('/')
    expect(links('Tabs')).toEqual(['Home', 'Search', 'Requests'])
    await userEvent.click(screen.getByRole('button', { name: /^More/ }))
    await screen.findByRole('dialog')
    expect(links('More')).toEqual([
      'Library',
      'Downloads',
      'Notifications',
      'Preferences',
      'Settings',
    ])
  })
})

describe('settings', () => {
  test('its pages replace the links, and the way out leads back', async () => {
    const { router } = await open('/downloads')
    await userEvent.click(nav('Main').getByRole('link', { name: 'Settings' }))
    await waitFor(() => expect(router.currentRoute.value.path).toBe('/settings/general'))

    expect(screen.queryByRole('navigation', { name: 'Main' })).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('link', { name: 'Leave Settings' }))
    await waitFor(() => expect(router.currentRoute.value.path).toBe('/downloads'))
    expect(links('Main')).toContain('Downloads')
  })

  test.each([
    ['admin.settings.read', ['General', 'Email']],
    ['admin.users.manage', ['Users']],
    ['admin.rules.read', ['Quality profiles', 'Routing', 'Name templates']],
    ['admin.indexers.read', ['Indexers']],
    ['admin.downloaders.read', ['Downloaders']],
    ['library.write', ['Libraries']],
  ])('%s opens only its own pages', async (permission, pages) => {
    const { router } = await open('/settings', { permissions: [permission] })
    await waitFor(() => expect(links('Settings')).toEqual(pages))
    expect(await screen.findByRole('heading', { name: pages[0] })).toBeInTheDocument()

    const refused = permission === 'admin.users.manage' ? '/settings/general' : '/settings/users'
    await router.push(refused)
    expect(router.currentRoute.value.path).toBe('/')
  })

  test('on a phone it opens as a list, and each page leads back to it', async () => {
    vi.stubGlobal('matchMedia', () => Object.assign(new EventTarget(), { matches: false }))
    onTestFinished(() => void vi.unstubAllGlobals())
    const { router } = await open('/settings')
    const main = within(screen.getByRole('main'))
    await userEvent.click(await main.findByRole('link', { name: 'Routing' }))
    expect(await main.findByRole('heading', { name: 'Routing' })).toBeInTheDocument()
    await userEvent.click(main.getByRole('link', { name: 'Settings' }))
    await waitFor(() => expect(router.currentRoute.value.path).toBe('/settings'))
  })

  test('without any of its permissions there is no Settings at all', async () => {
    const { router } = await open('/settings', { permissions: ['library.read'] })
    expect(router.currentRoute.value.path).toBe('/')
    expect(links('Main')).not.toContain('Settings')
  })
})

describe('the current place', () => {
  const current = (name: string) =>
    nav(name)
      .getAllByRole('link')
      .filter((link) => link.hasAttribute('aria-current'))
      .map((link) => link.textContent?.trim())

  test.each([
    ['/', 'Home'],
    ['/library', 'Library'],
    ['/downloads', 'Downloads'],
    // A page below the library whose address doesn't say so.
    ['/dev/artwork', 'Library'],
  ])('%s marks %s', async (at, label) => {
    await open(at)
    expect(current('Main')).toEqual([label])
  })

  test('a page of settings is marked in its list', async () => {
    await open('/settings/routing')
    expect(current('Settings')).toEqual(['Routing'])
  })

  test('on a phone, More is marked for a page it holds', async () => {
    await open('/library')
    expect(current('Tabs')).toEqual([])
    expect(screen.getByRole('button', { name: /^More/ })).toHaveAttribute('aria-current')
  })
})

test('opening a page moves the keyboard into it', async () => {
  await open('/')
  await userEvent.click(nav('Main').getByRole('link', { name: 'Library' }))
  await screen.findByRole('heading', { name: 'Library' })
  await waitFor(() => expect(screen.getByRole('main')).toHaveFocus())
})

test('the account menu gives the keyboard to the page it opens, or back to its button', async () => {
  await open('/')
  const button = screen.getByRole('button', { name: 'member' })
  await userEvent.click(button)
  await screen.findByRole('menuitem', { name: 'Preferences' })
  await userEvent.keyboard('{Escape}')
  await waitFor(() => expect(button).toHaveFocus())

  await userEvent.click(button)
  await userEvent.click(await screen.findByRole('menuitem', { name: 'Preferences' }))
  await waitFor(() => expect(screen.getByRole('main')).toHaveFocus())
})

test('a keyboard user can skip the links', async () => {
  await open('/')
  await userEvent.tab()
  expect(screen.getByRole('button', { name: 'Skip to page' })).toHaveFocus()
  await userEvent.keyboard('{Enter}')
  expect(screen.getByRole('main')).toHaveFocus()
})

test('a failed download stops counting once it has been retried', async () => {
  serveSession({
    signedIn: true,
    me: { perspective: 'operator', permissions: ['jobs.read'] },
  })
  serveEventStream()
  server.use(
    handleDownloadJobsList({
      body: [
        job({ id: 'a', importStatus: 'download_failed' }),
        job({ id: 'b', previousJobId: 'a' }),
        job({ id: 'c', importStatus: 'import_failed' }),
      ],
    }),
  )
  await bootApp()
  expect(await screen.findByRole('link', { name: 'Downloads, 1 failed' })).toBeInTheDocument()
})

// The realtime bindings register for the whole file, so this is the only test
// that installs them.
test("an operator's counts follow the server, and Matching comes and goes with its files", async () => {
  const { queryClient, stream } = await open('/')
  installRealtime(queryClient)
  await waitFor(() => expect(isConnected.value).toBe(true))
  expect(links('Main')).not.toContain('Matching')

  server.use(
    handleRequestsList({ body: [request()] }),
    handleUnmatchedFilesList({ body: unmatchedFiles(12) }),
    handleNotificationsUnreadCount({ body: { count: 0 } }),
  )
  stream.send('request_queue_updated', { requestId: 'a1' })
  stream.send('scan_completed', {})
  stream.send('download_job_updated', job({ id: 'a', importStatus: 'import_failed' }))

  const main = nav('Main')
  expect(
    await main.findByRole('link', { name: 'Requests, 1 waiting for a decision' }),
  ).toBeInTheDocument()
  expect(
    await main.findByRole('link', { name: 'Matching, 12 waiting for a match' }),
  ).toBeInTheDocument()
  expect(main.getByRole('link', { name: 'Downloads, 1 failed' })).toBeInTheDocument()

  server.use(handleUnmatchedFilesList({ body: unmatchedFiles(0) }))
  stream.send('unmatched_files_updated', { fileId: 'f1' })
  await waitFor(() => expect(main.queryByRole('link', { name: /Matching/ })).toBeNull())
})
