import { expect, test } from 'vitest'
import { screen, waitFor } from '@testing-library/vue'
import {
  handleDownloadJobsList,
  handleLibrariesGet,
  handleMediaGetMovie,
  handleTitleStatusGet,
  handleTrackingByTmdb,
  handleTrackingProposals,
} from '@/client/msw.gen'
import type { MovieDetail, ProposalView, TitleStatus } from '@/client/types.gen'
import { server } from '@/test/server'
import { operator, renderWithApp, requester, type Viewer } from '@/test/render'
import { request, titleStatus } from '@/test/fixtures'
import Movie from './Movie.vue'

const TMDB_ID = 693134
const TRACKING_ID = '20000000-0000-0000-0000-000000000001'

const movie: MovieDetail = {
  tmdbId: TMDB_ID,
  title: 'Dune: Part Two',
  overview: '',
  status: 'Released',
  files: [
    {
      id: '50000000-0000-0000-0000-000000000001',
      libraryId: '60000000-0000-0000-0000-000000000001',
      path: '/movies/Dune Part Two (2024)/Dune Part Two (2024).mkv',
      status: 'available',
    },
  ],
}

const proposal: ProposalView = {
  id: '70000000-0000-0000-0000-000000000001',
  trackingId: TRACKING_ID,
  mediaItemId: '40000000-0000-0000-0000-000000000001',
  mediaType: 'movie',
  candidateTitle: 'Dune.Part.Two.2024.2160p.WEB-DL',
  candidateLink: '',
  guid: 'guid-1',
  bin: { Resolution: '2160p', Source: 'webdl', Modifier: '' },
  size: 20_000_000_000,
  seeders: 50,
  score: 0,
  isPack: false,
  coveredEpisodeIds: null,
  coveredWantIds: null,
  downloaderId: '80000000-0000-0000-0000-000000000001',
  indexerId: 1,
  libraryId: '60000000-0000-0000-0000-000000000001',
  nameTemplateId: '90000000-0000-0000-0000-000000000001',
  protocol: 'torrent',
  createdAt: '2026-11-01T12:00:00Z',
  updatedAt: '2026-11-01T12:00:00Z',
}

/**
 * Serves the Movie page: a movie with a file in a library, a tracking holding one
 * download suggestion, and the given title status. Returns a probe reporting
 * whether the tracking read has been answered — the read the AttentionCard's
 * suggestion fetch waits on.
 */
function serveMoviePage(status: TitleStatus) {
  const probe = { trackingServed: false }
  server.use(
    handleMediaGetMovie({ body: movie }),
    handleTitleStatusGet({ body: status }),
    handleTrackingByTmdb(() => {
      probe.trackingServed = true
      return Response.json({
        wants: [],
        tracking: {
          id: TRACKING_ID,
          mediaItemId: proposal.mediaItemId,
          qualityProfileId: 'a0000000-0000-0000-0000-000000000001',
          autonomyBackfill: 'propose',
          autonomyOngoing: 'propose',
          scheduleStrategy: 'default',
          scope: 'all',
          state: 'active',
          upgradeBehavior: 'none',
          createdAt: '2026-11-01T12:00:00Z',
          updatedAt: '2026-11-01T12:00:00Z',
        },
      })
    }),
    handleTrackingProposals({ body: [proposal] }),
    handleDownloadJobsList({ body: [] }),
    handleLibrariesGet({
      body: {
        id: movie.files![0]!.libraryId,
        name: 'Movies',
        type: 'movie',
        rootPath: '/movies',
        default: true,
        enabled: true,
        createdAt: '2026-11-01T12:00:00Z',
        updatedAt: '2026-11-01T12:00:00Z',
      },
    }),
  )
  return probe
}

function renderMoviePage(viewer: Viewer) {
  renderWithApp(Movie, { viewer, route: { path: '/movie/:id', at: `/movie/${TMDB_ID}` } })
}

// The AttentionCard fetches its suggestions only after the tracking read
// lands, so a look without it is asserted once that read has been answered and
// the follow-up fetch has had time to render.
async function settled(probe: { trackingServed: boolean }) {
  await screen.findByRole('heading', { name: movie.title })
  await waitFor(() => expect(probe.trackingServed).toBe(true))
  await new Promise((resolve) => setTimeout(resolve, 50))
}

const searching = titleStatus({ state: 'searching' })

test('REQ-ROLE-002: the operator perspective shows Local Files and the attention card on the Movie page', async () => {
  serveMoviePage(searching)
  renderMoviePage(operator)

  expect(await screen.findByRole('heading', { name: 'Local Files' })).toBeInTheDocument()
  expect(await screen.findByText('Needs your attention')).toBeInTheDocument()
})

test('REQ-ROLE-002: the requester perspective shows neither Local Files nor the attention card on the Movie page', async () => {
  const probe = serveMoviePage(searching)
  renderMoviePage(requester)

  await settled(probe)
  expect(screen.queryByRole('heading', { name: 'Local Files' })).not.toBeInTheDocument()
  expect(screen.queryByText('Needs your attention')).not.toBeInTheDocument()
})

test('REQ-ROLE-002: the Movie page takes its look from the role, not from job keys', async () => {
  const probe = serveMoviePage(searching)
  renderMoviePage({
    ...requester,
    permissions: [...requester.permissions, 'jobs.read', 'jobs.manage'],
  })

  await settled(probe)
  expect(screen.queryByRole('heading', { name: 'Local Files' })).not.toBeInTheDocument()
  expect(screen.queryByText('Needs your attention')).not.toBeInTheDocument()
})

test('REQ-ROLE-006: an operator with a live request of their own sees the operator look plus the request state', async () => {
  const own = request({ status: 'pending', requestedBy: operator.sub, spawnedTrackingId: '' })
  serveMoviePage(
    titleStatus({
      state: 'awaiting_approval',
      active: false,
      counts: { available: 0, total: 1, working: 0 },
      viewer: { isRequester: true, requestId: own.id, intent: { tier: 'HD' } },
    }),
  )
  renderMoviePage(operator)

  expect(await screen.findByText('Your request is awaiting approval')).toBeInTheDocument()
  expect(await screen.findByRole('heading', { name: 'Local Files' })).toBeInTheDocument()
  expect(await screen.findByText('Needs your attention')).toBeInTheDocument()
})

test('REQ-ROLE-002: the attention card fetches and acts on suggestions only with jobs.manage, whatever the perspective', async () => {
  let proposalsFetched = false
  const probe = serveMoviePage(searching)
  server.use(
    handleTrackingProposals(() => {
      proposalsFetched = true
      return Response.json([proposal])
    }),
  )
  renderMoviePage({
    ...operator,
    permissions: operator.permissions.filter((p) => p !== 'jobs.manage'),
  })

  await settled(probe)
  expect(proposalsFetched).toBe(false)
  expect(screen.queryByRole('button', { name: 'Approve' })).not.toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Decline' })).not.toBeInTheDocument()
})
