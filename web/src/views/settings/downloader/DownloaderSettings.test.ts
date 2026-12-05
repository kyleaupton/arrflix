import { expect, test } from 'vitest'
import { screen, waitFor, within } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { HttpResponse } from 'msw'
import {
  handleDownloadersList,
  handleDownloadersPathCheck,
  handleDownloadersPathChecks,
  handleDownloadersTest,
  handleDownloadersUpdate,
} from '@/client/msw.gen'
import type { DownloadersUpdateData, PathCheck, TestResult } from '@/client/types.gen'
import { server } from '@/test/server'
import { renderWithApp, type Viewer } from '@/test/render'
import { downloader, pathCheck } from '@/test/fixtures'
import DownloaderSettings from './DownloaderSettings.vue'

const admin: Viewer = {
  sub: '00000000-0000-0000-0000-0000000000aa',
  permissions: ['admin.downloaders.manage'],
}

const qbit = downloader({ id: '40000000-0000-0000-0000-000000000001', name: 'qBittorrent' })

const cannotSee: PathCheck = pathCheck({
  status: 'not_visible',
  found: [],
  missing: {
    name: 'Some.Movie.2024.mkv',
    downloaderPath: '/downloads/Some.Movie.2024.mkv',
    arrflixPath: '/downloads/Some.Movie.2024.mkv',
    size: 4_500_000_000,
    problem: 'missing',
  },
})

async function openEditDialog(): Promise<HTMLElement> {
  // Opened from the keyboard: jsdom lacks the pointer-capture API Reka's
  // pointer path calls.
  ;(await screen.findByRole('button', { name: /open menu/i })).focus()
  await userEvent.keyboard('{Enter}')
  await userEvent.click(await screen.findByRole('menuitem', { name: /edit/i }))
  return screen.findByRole('dialog')
}

test('REQ-PATH-004: editing a downloader shows the evidence that Arrflix can see its downloads, and whether imports hardlink', async () => {
  server.use(
    handleDownloadersList({ body: [qbit] }),
    handleDownloadersPathChecks({ body: [{ downloaderId: qbit.id, check: pathCheck() }] }),
    handleDownloadersPathCheck({
      body: pathCheck({
        libraries: [
          { libraryId: 'l1', libraryName: 'Movies', rootPath: '/data/movies', verdict: 'hardlink' },
          { libraryId: 'l2', libraryName: 'TV', rootPath: '/tv', verdict: 'copy' },
        ],
      }),
    }),
  )
  renderWithApp(DownloaderSettings, { viewer: admin })

  const dialog = await openEditDialog()
  const result = await within(dialog).findByTestId('path-check-result')
  await waitFor(() => expect(result).toHaveTextContent("Arrflix can see qBittorrent's downloads"))
  expect(result).toHaveTextContent(
    'Found a recent download, e.g. Some.Movie.2024.mkv (4.5 GB) at /data/torrents/Some.Movie.2024.mkv.',
  )
  expect(result).toHaveTextContent('Movies: hardlinks')
  expect(result).toHaveTextContent('TV: different disk, so imports copy')
})

test('an admin adds a mapping, sees the check pass with it, and saves it with the downloader', async () => {
  const saved: DownloadersUpdateData['body'][] = []
  server.use(
    handleDownloadersList({ body: [qbit] }),
    handleDownloadersPathChecks({ body: [{ downloaderId: qbit.id, check: cannotSee }] }),
    handleDownloadersPathCheck(async ({ request }) => {
      const body = await request.json()
      const mapped = body.pathMappings?.some(
        (m) => m.downloaderPath === '/downloads' && m.arrflixPath === '/data/torrents',
      )
      return HttpResponse.json(mapped ? pathCheck() : cannotSee)
    }),
    handleDownloadersUpdate(async ({ request }) => {
      const body = await request.json()
      saved.push(body)
      return HttpResponse.json(downloader({ ...qbit, pathMappings: body.pathMappings ?? [] }))
    }),
  )
  renderWithApp(DownloaderSettings, { viewer: admin })

  const dialog = await openEditDialog()
  const result = await within(dialog).findByTestId('path-check-result')
  await waitFor(() =>
    expect(result).toHaveTextContent(
      'qBittorrent has Some.Movie.2024.mkv at /downloads/Some.Movie.2024.mkv. Arrflix looked at /downloads/Some.Movie.2024.mkv and found nothing.',
    ),
  )

  await userEvent.click(within(dialog).getByRole('button', { name: /add mapping/i }))
  await userEvent.type(
    within(dialog).getByRole('textbox', { name: 'Path in qBittorrent, mapping 1' }),
    '/downloads',
  )
  await userEvent.type(
    within(dialog).getByRole('textbox', { name: 'Path in Arrflix, mapping 1' }),
    '/data/torrents',
  )
  await waitFor(() => expect(result).toHaveTextContent("Arrflix can see qBittorrent's downloads"), {
    timeout: 3000,
  })

  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(saved).toHaveLength(1))
  expect(saved[0]?.pathMappings).toEqual([
    { downloaderPath: '/downloads', arrflixPath: '/data/torrents' },
  ])
})

test("REQ-PATH-004: saving while Arrflix can't see the downloads asks first", async () => {
  const saved: DownloadersUpdateData['body'][] = []
  server.use(
    handleDownloadersList({ body: [qbit] }),
    handleDownloadersPathChecks({ body: [{ downloaderId: qbit.id, check: cannotSee }] }),
    handleDownloadersPathCheck({ body: cannotSee }),
    handleDownloadersUpdate(async ({ request }) => {
      saved.push(await request.json())
      return HttpResponse.json(qbit)
    }),
  )
  renderWithApp(DownloaderSettings, { viewer: admin })

  const dialog = await openEditDialog()
  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await userEvent.click(await screen.findByRole('button', { name: 'Keep editing' }))
  expect(saved).toHaveLength(0)

  await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await userEvent.click(await screen.findByRole('button', { name: 'Save anyway' }))
  await waitFor(() => expect(saved).toHaveLength(1))
})

test("the downloader list flags a downloader whose downloads Arrflix can't see", async () => {
  const other = downloader({ id: '40000000-0000-0000-0000-000000000002', name: 'Seedbox' })
  server.use(
    handleDownloadersList({ body: [qbit, other] }),
    handleDownloadersPathChecks({
      body: [
        { downloaderId: qbit.id, check: cannotSee },
        { downloaderId: other.id, check: pathCheck() },
      ],
    }),
  )
  renderWithApp(DownloaderSettings, { viewer: admin })

  const warning = await screen.findByTestId('downloader-path-warning')
  expect(warning).toHaveTextContent("⚠ Can't see downloads")
  expect(warning).toHaveAttribute(
    'title',
    "Arrflix can't see qBittorrent's downloads. qBittorrent has Some.Movie.2024.mkv at /downloads/Some.Movie.2024.mkv. Arrflix looked at /downloads/Some.Movie.2024.mkv and found nothing.",
  )
  expect(screen.getAllByTestId('downloader-path-warning')).toHaveLength(1)
})

const loginFailures = {
  rejected: 'qBittorrent rejected the username or password.',
  banned:
    'qBittorrent has blocked Arrflix after too many failed logins. Wait for the ban to expire or restart qBittorrent, then click Test.',
  unreachable: "Couldn't reach qBittorrent. Check that it's running and the URL is correct.",
}

test.each(Object.entries(loginFailures))(
  'the downloader list says why a %s login failed',
  async (_cause, message) => {
    const failing = downloader({ initialized: false, connectionError: message })
    const other = downloader({ id: '40000000-0000-0000-0000-000000000002', name: 'Seedbox' })
    server.use(
      handleDownloadersList({ body: [failing, other] }),
      handleDownloadersPathChecks({
        body: [
          { downloaderId: failing.id, check: pathCheck({ status: 'unavailable', message }) },
          { downloaderId: other.id, check: pathCheck() },
        ],
      }),
    )
    renderWithApp(DownloaderSettings, { viewer: admin })

    const shown = await screen.findByTestId('downloader-connection-error')
    expect(shown).toHaveTextContent(message)
    expect(screen.getAllByTestId('downloader-connection-error')).toHaveLength(1)
  },
)

test("the dialog's path check shows a failed login in the client's words", async () => {
  const message = loginFailures.banned
  server.use(
    handleDownloadersList({ body: [qbit] }),
    handleDownloadersPathChecks({ body: [{ downloaderId: qbit.id, check: pathCheck() }] }),
    handleDownloadersPathCheck({ body: pathCheck({ status: 'unavailable', message }) }),
  )
  renderWithApp(DownloaderSettings, { viewer: admin })

  const dialog = await openEditDialog()
  const result = await within(dialog).findByTestId('path-check-result')
  await waitFor(() => expect(result).toHaveTextContent("Couldn't check paths"))
  expect(result).toHaveTextContent(message)
  expect(result).not.toHaveTextContent(message + '.')
})

test.each<[string, TestResult, string | undefined]>([
  [
    'a successful Test clears it',
    { success: true, message: 'Connected', version: 'v5.0.0' },
    undefined,
  ],
  [
    'a failed Test replaces it with the new cause',
    { success: false, message: 'Connection failed', error: loginFailures.banned },
    loginFailures.banned,
  ],
])(
  "the downloader's row refreshes its login failure after Test: %s",
  async (_case, result, after) => {
    const failing = downloader({
      ...qbit,
      initialized: false,
      connectionError: loginFailures.rejected,
    })
    server.use(
      handleDownloadersList({ body: [failing] }),
      handleDownloadersPathChecks({ body: [{ downloaderId: qbit.id, check: pathCheck() }] }),
    )
    renderWithApp(DownloaderSettings, { viewer: admin })
    expect(await screen.findByTestId('downloader-connection-error')).toHaveTextContent(
      loginFailures.rejected,
    )

    const now = after
      ? downloader({ ...qbit, initialized: false, connectionError: after })
      : downloader({ ...qbit, initialized: true })
    server.use(handleDownloadersList({ body: [now] }), handleDownloadersTest({ body: result }))
    ;(await screen.findByRole('button', { name: /open menu/i })).focus()
    await userEvent.keyboard('{Enter}')
    await userEvent.click(await screen.findByRole('menuitem', { name: /test/i }))

    if (after) {
      await waitFor(() =>
        expect(screen.getByTestId('downloader-connection-error')).toHaveTextContent(after),
      )
    } else {
      await waitFor(() =>
        expect(screen.queryByTestId('downloader-connection-error')).not.toBeInTheDocument(),
      )
    }
  },
)
