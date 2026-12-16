import { expect, test } from 'vitest'
import { screen } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import {
  handleDownloadersList,
  handleLibrariesList,
  handleNameTemplatesList,
  handleRoutingEvaluate,
  handleRoutingGetFields,
  handleRoutingListRules,
} from '@/client/msw.gen'
import { HttpResponse } from 'msw'
import type { RoutingEvaluateData, RoutingSimulation } from '@/client/types.gen'
import { server } from '@/test/server'
import { renderWithApp } from '@/test/render'
import RoutingSettings from './RoutingSettings.vue'

function settingsReads() {
  return [
    handleRoutingListRules({ body: [] }),
    handleRoutingGetFields({ body: [] }),
    handleLibrariesList({ body: [] }),
    handleNameTemplatesList({ body: [] }),
    handleDownloadersList({ body: [] }),
  ]
}

function evaluation(overrides: Partial<RoutingSimulation> = {}): RoutingSimulation {
  return {
    rules: [],
    fired: [],
    final: {},
    fellBack: { downloader: true, library: true, nameTemplate: true },
    missing: [],
    ...overrides,
  }
}

async function dryRun(title: string) {
  await userEvent.type(
    await screen.findByPlaceholderText('e.g. Dune.2021.2160p.BluRay.REMUX-FraMeSToR'),
    title,
  )
  await userEvent.click(screen.getByRole('button', { name: 'Evaluate' }))
}

test('REQ-PATH-002: the dry run shows the routed save location in both frames', async () => {
  server.use(
    ...settingsReads(),
    handleRoutingEvaluate({
      body: evaluation({
        final: { saveTo: '/data/torrents/4k' },
        downloaderSavePath: '/downloads/4k',
      }),
    }),
  )
  renderWithApp(RoutingSettings)

  await dryRun('Dune.2021.2160p.BluRay.REMUX-FraMeSToR')

  expect(await screen.findByText('/data/torrents/4k')).toBeInTheDocument()
  expect(screen.getByText('Downloader sees /downloads/4k')).toBeInTheDocument()
})

test('REQ-PATH-002: the dry run shows an unset save location as left to the downloader', async () => {
  server.use(...settingsReads(), handleRoutingEvaluate({ body: evaluation() }))
  renderWithApp(RoutingSettings)

  await dryRun('Dune.2021.1080p.BluRay.x264-GRP')

  expect(await screen.findByText('Not set: the downloader decides')).toBeInTheDocument()
})

test("REQ-MCP-004: the dry run sends only the title and media type, and names what wasn't given", async () => {
  const sent: RoutingEvaluateData['body'][] = []
  server.use(
    ...settingsReads(),
    handleRoutingEvaluate(async ({ request }) => {
      sent.push(await request.json())
      return HttpResponse.json(
        evaluation({
          missing: [
            { path: 'candidate.seeders', label: 'Seeders' },
            { path: 'candidate.size', label: 'Size' },
          ],
        }),
      )
    }),
  )
  renderWithApp(RoutingSettings)

  await dryRun('Dune.2021.1080p.BluRay.x264-GRP')

  expect(
    await screen.findByText("Not checked, because it wasn't given: Seeders, Size"),
  ).toBeInTheDocument()
  expect(sent).toEqual([
    { mediaType: 'movie', candidate: { title: 'Dune.2021.1080p.BluRay.x264-GRP' } },
  ])
})

test('REQ-MCP-004: the dry run shows no missing line when nothing was missing', async () => {
  server.use(...settingsReads(), handleRoutingEvaluate({ body: evaluation() }))
  renderWithApp(RoutingSettings)

  await dryRun('Dune.2021.1080p.BluRay.x264-GRP')

  expect(await screen.findByText('Not set: the downloader decides')).toBeInTheDocument()
  expect(screen.queryByText(/Not checked, because/)).not.toBeInTheDocument()
})
