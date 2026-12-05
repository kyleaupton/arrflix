import { expect, test } from 'vitest'
import { defineComponent, h } from 'vue'
import { useRoute } from 'vue-router'
import { HttpResponse } from 'msw'
import { screen, waitFor, within } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import {
  handleNotificationsList,
  handleNotificationsMarkRead,
  handleNotificationsUnreadCount,
} from '@/client/msw.gen'
import type { InboxNotification } from '@/client/types.gen'
import { server } from '@/test/server'
import { renderWithApp } from '@/test/render'
import { useAuthStore } from '@/stores/auth'
import NotificationBell from './NotificationBell.vue'

// The bell's queries run only for a signed-in session, which the token marks.
function renderBell() {
  renderWithApp(NotificationBell)
  useAuthStore().token = 'test-token'
}

function pendingRequest(overrides: Partial<InboxNotification> = {}): InboxNotification {
  return {
    id: crypto.randomUUID(),
    eventType: 'request.pending',
    title: 'New request: Arrival',
    body: 'req_a asked for Arrival (2016).',
    payload: { requestId: crypto.randomUUID(), media: { title: 'Arrival' } },
    createdAt: new Date().toISOString(),
    ...overrides,
  }
}

test('REQ-APPROVE-003: a decided request shows dimmed with its outcome and is not unread', async () => {
  const decided = pendingRequest({
    title: 'New request: Dune',
    resolvedAt: new Date().toISOString(),
    resolution: 'approved',
  })
  const open = pendingRequest({ title: 'New request: Arrival' })
  // Only the open request is unread: the API leaves resolved rows out of the count.
  server.use(
    handleNotificationsUnreadCount({ body: { count: 1 } }),
    handleNotificationsList({ body: [decided, open] }),
  )
  const user = userEvent.setup()
  renderBell()

  const bell = screen.getByRole('button', { name: 'Notifications' })
  expect(await within(bell).findByText('1')).toBeInTheDocument()
  await user.click(bell)

  const decidedRow = (await screen.findByText('New request: Dune')).closest('button')!
  expect(decidedRow).toHaveClass('opacity-60')
  expect(within(decidedRow).getByText(/Approved/)).toBeInTheDocument()
  expect(within(decidedRow).queryByLabelText('Unread')).toBeNull()

  const openRow = screen.getByText('New request: Arrival').closest('button')!
  expect(openRow).not.toHaveClass('opacity-60')
  expect(within(openRow).getByLabelText('Unread')).toBeInTheDocument()

  // Opening a resolved entry has nothing to clear: no mark-read call (MSW would
  // fail the test on an undeclared request) and the badge keeps its count.
  await user.click(decidedRow)
  expect(within(bell).getByText('1')).toBeInTheDocument()
})

test.each([
  ['denied', 'Declined'],
  ['withdrawn', 'Withdrawn'],
] as const)('a %s request is labelled %s in the bell', async (resolution, label) => {
  server.use(
    handleNotificationsUnreadCount({ body: { count: 0 } }),
    handleNotificationsList({
      body: [pendingRequest({ resolvedAt: new Date().toISOString(), resolution })],
    }),
  )
  const user = userEvent.setup()
  renderBell()

  await user.click(screen.getByRole('button', { name: 'Notifications' }))
  const row = (await screen.findByText('New request: Arrival')).closest('button')!
  expect(within(row).getByText(new RegExp(label))).toBeInTheDocument()
})

// The bell beside a readout of the router's current location, so a test can see
// where a tap navigated.
const BellWithLocation = defineComponent({
  setup() {
    const route = useRoute()
    return () => [h(NotificationBell), h('output', { 'aria-label': 'Location' }, route.fullPath)]
  },
})

function entry(overrides: Partial<InboxNotification>): InboxNotification {
  return {
    id: crypto.randomUUID(),
    eventType: 'want.available',
    title: 'Arrival is ready',
    body: 'Arrival (2016) is ready to watch.',
    payload: {},
    createdAt: new Date().toISOString(),
    ...overrides,
  }
}

test.each([
  [
    'a want.available movie entry opens the movie',
    entry({ payload: { media: { title: 'Arrival', tmdbId: 329865, type: 'movie' } } }),
    '/movie/329865',
  ],
  [
    'an episode entry opens the series',
    entry({
      eventType: 'episode.available',
      title: 'Severance S02E03 is ready',
      payload: { media: { title: 'Severance', tmdbId: 95396, type: 'series' } },
    }),
    '/series/95396',
  ],
  [
    'a season entry opens the series',
    entry({
      eventType: 'season.available',
      title: 'Severance season 2 is ready',
      payload: { media: { title: 'Severance', tmdbId: 95396, type: 'series' } },
    }),
    '/series/95396',
  ],
  [
    'a request.pending entry opens the review queue',
    pendingRequest({ payload: { media: { title: 'Arrival', tmdbId: 329865, type: 'movie' } } }),
    '/requests?tab=queue',
  ],
])('tapping a bell entry marks it read and opens its target: %s', async (_, n, want) => {
  const marked: string[] = []
  server.use(
    handleNotificationsUnreadCount({ body: { count: 1 } }),
    handleNotificationsList({ body: [n] }),
    handleNotificationsMarkRead(({ params }) => {
      marked.push(params.id)
      return new HttpResponse(null, { status: 204 })
    }),
  )
  const user = userEvent.setup()
  renderWithApp(BellWithLocation)
  useAuthStore().token = 'test-token'

  await user.click(screen.getByRole('button', { name: 'Notifications' }))
  await user.click((await screen.findByText(n.title)).closest('button')!)

  await waitFor(() => expect(screen.getByLabelText('Location')).toHaveTextContent(want))
  expect(screen.getByLabelText('Location').textContent).toBe(want)
  await waitFor(() => expect(marked).toEqual([n.id]))
  // The popover closes on the way out.
  expect(screen.queryByText(n.title)).toBeNull()
})

test('tapping a resolved entry opens its target without marking it read', async () => {
  server.use(
    handleNotificationsUnreadCount({ body: { count: 0 } }),
    handleNotificationsList({
      body: [pendingRequest({ resolvedAt: new Date().toISOString(), resolution: 'approved' })],
    }),
  )
  const user = userEvent.setup()
  renderWithApp(BellWithLocation)
  useAuthStore().token = 'test-token'

  await user.click(screen.getByRole('button', { name: 'Notifications' }))
  await user.click((await screen.findByText('New request: Arrival')).closest('button')!)

  // No mark-read handler is declared, so a mark-read call would fail the test.
  await waitFor(() =>
    expect(screen.getByLabelText('Location')).toHaveTextContent('/requests?tab=queue'),
  )
})
