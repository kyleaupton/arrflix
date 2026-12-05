import { expect, test } from 'vitest'
import { defineComponent, h } from 'vue'
import { screen, waitFor } from '@testing-library/vue'
import { handleTitleStatusGet } from '@/client/msw.gen'
import type { MovieDetail } from '@/client/types.gen'
import { useTitleStatus } from '@/composables/useTitleStatus'
import { recordTitleProgress } from '@/realtime/titleProgress'
import { server } from '@/test/server'
import { operator, renderWithApp, requester, type Viewer } from '@/test/render'
import { titleStatus } from '@/test/fixtures'
import MovieStatusCard from './MovieStatusCard.vue'

function movie(overrides: Partial<MovieDetail> = {}): MovieDetail {
  return {
    tmdbId: 693134,
    title: 'Dune: Part Two',
    overview: '',
    status: 'Released',
    files: [],
    ...overrides,
  }
}

const requestedNotOut = titleStatus({
  state: 'unreleased',
  active: false,
  counts: { available: 0, total: 1, working: 0 },
  viewer: { isRequester: true },
})

test('REQ-UNREL-001: a requested movie with an announced home release says when it is expected', async () => {
  server.use(
    handleTitleStatusGet({ body: { ...requestedNotOut, homeReleaseDate: '2099-09-12T00:00:00Z' } }),
  )
  renderWithApp(MovieStatusCard, {
    props: { movie: movie({ releaseDates: { theatrical: '2099-07-03', digital: '2099-09-12' } }) },
  })

  expect(await screen.findByText('Expected 12 Sep')).toBeInTheDocument()
  expect(screen.queryByText(/searching/i)).not.toBeInTheDocument()
})

test('REQ-UNREL-001: a requested movie already in cinemas with no home release announced says so', async () => {
  server.use(handleTitleStatusGet({ body: requestedNotOut }))
  renderWithApp(MovieStatusCard, {
    props: {
      movie: movie({ releaseDate: '2020-07-03', releaseDates: { theatrical: '2020-07-03' } }),
    },
  })

  expect(await screen.findByText('In cinemas · home release not announced yet')).toBeInTheDocument()
  expect(screen.queryByText(/searching/i)).not.toBeInTheDocument()
})

test('REQ-UNREL-001: a requested movie not yet in cinemas gives its cinema date and no home date', async () => {
  server.use(handleTitleStatusGet({ body: requestedNotOut }))
  renderWithApp(MovieStatusCard, {
    props: {
      movie: movie({ releaseDate: '2099-07-03', releaseDates: { theatrical: '2099-07-03' } }),
    },
  })

  expect(
    await screen.findByText('In cinemas 3 Jul · home release not announced yet'),
  ).toBeInTheDocument()
  expect(screen.queryByText(/searching/i)).not.toBeInTheDocument()
})

const notRequested = titleStatus({
  state: 'not_requested',
  active: false,
  counts: { available: 0, total: 1, working: 0 },
})

test('a back-catalogue movie nobody requested shows its full release date and no home release', async () => {
  server.use(handleTitleStatusGet({ body: notRequested }))
  renderWithApp(MovieStatusCard, {
    props: {
      movie: movie({ releaseDate: '1975-06-20', releaseDates: { theatrical: '1975-06-20' } }),
    },
  })

  expect(await screen.findByText('Released Jun 20, 1975')).toBeInTheDocument()
  expect(screen.queryByText(/home release/i)).not.toBeInTheDocument()
})

test('a movie nobody requested that is in cinemas gives its cinema and digital dates', async () => {
  server.use(handleTitleStatusGet({ body: notRequested }))
  renderWithApp(MovieStatusCard, {
    props: {
      movie: movie({
        releaseDate: '2099-07-03',
        releaseDates: { theatrical: '2099-07-03', digital: '2099-09-12' },
      }),
    },
  })

  expect(await screen.findByText('In cinemas 3 Jul · digital release 12 Sep')).toBeInTheDocument()
})

// The card next to a probe that prints the same title-status query's state, so
// a test can wait for the status to land before asserting the card is absent.
const CardWithProbe = defineComponent({
  props: { movie: { type: Object as () => MovieDetail, required: true } },
  setup(props) {
    const { status } = useTitleStatus('movie', props.movie.tmdbId)
    return () => [
      h('output', { 'aria-label': 'loaded state' }, status.value?.state ?? ''),
      h(MovieStatusCard, { movie: props.movie }),
    ]
  },
})

const available = titleStatus({
  state: 'available',
  active: false,
  counts: { available: 1, total: 1, working: 0 },
  library: { fileCount: 1, hasFiles: true },
})

const downloading = titleStatus({ state: 'downloading', phase: 'downloading', active: true })

// 2 MB/s renders as "2 MB/s".
const speed = /MB\/s/

async function renderAvailable(viewer: Viewer) {
  server.use(handleTitleStatusGet({ body: available }))
  renderWithApp(CardWithProbe, { props: { movie: movie() }, viewer })
  await waitFor(() => expect(screen.getByLabelText('loaded state')).toHaveTextContent('available'))
}

async function renderDownloading(viewer: Viewer) {
  recordTitleProgress({
    mediaType: 'movie',
    tmdbId: movie().tmdbId,
    progress: 0.42,
    bytesPerSecond: 2_000_000,
    etaSeconds: 600,
  })
  server.use(handleTitleStatusGet({ body: downloading }))
  renderWithApp(MovieStatusCard, { props: { movie: movie() }, viewer })
  return await screen.findByText(/^42%/)
}

test('REQ-ROLE-002: the operator perspective hides the card once the movie is available', async () => {
  await renderAvailable(operator)
  expect(screen.queryByText('Available to watch')).not.toBeInTheDocument()
})

test('REQ-ROLE-002: the operator perspective shows download speed while downloading', async () => {
  expect(await renderDownloading(operator)).toHaveTextContent(speed)
})

test('REQ-ROLE-002: the requester perspective keeps the card once the movie is available', async () => {
  await renderAvailable(requester)
  expect(screen.getByText('Available to watch')).toBeInTheDocument()
})

test('REQ-ROLE-002: the requester perspective shows no download speed while downloading', async () => {
  expect(await renderDownloading(requester)).not.toHaveTextContent(speed)
})

// A requester-perspective viewer who happens to hold the operator's job keys.
const requesterWithJobKeys: Viewer = {
  ...requester,
  permissions: [...requester.permissions, 'jobs.read', 'jobs.manage'],
}

test('REQ-ROLE-002: job keys without the operator role keep the card once the movie is available', async () => {
  await renderAvailable(requesterWithJobKeys)
  expect(screen.getByText('Available to watch')).toBeInTheDocument()
})

test('REQ-ROLE-002: job keys without the operator role show no download speed', async () => {
  expect(await renderDownloading(requesterWithJobKeys)).not.toHaveTextContent(speed)
})
