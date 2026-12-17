import { expect, test } from 'vitest'
import { HttpResponse } from 'msw'
import { handleAuthRefresh, handleRequestsCreate, handleRequestsList } from '@/client/msw.gen'
import { requestsCreate, requestsList } from '@/client/sdk.gen'
import { problemMessage } from '@/lib/api'
import { useAuthStore } from '@/stores/auth'
import { bootApp, serveSession } from '@/test/app'
import { problem } from '@/test/fixtures'
import { serveEventStream } from '@/test/realtime'
import { server } from '@/test/server'

const page = [{ path: '/page', component: { render: () => 'Page' } }]

test('requests in flight when the token expires wait for one refresh, then succeed', async () => {
  const session = serveSession({ signedIn: true })
  serveEventStream()
  const bodies: unknown[] = []
  server.use(
    handleRequestsList(({ request }) =>
      session.accepts(request) ? HttpResponse.json([]) : problem(401, 'Unauthorized'),
    ),
    handleRequestsCreate(async ({ request }) => {
      if (!session.accepts(request)) return problem(401, 'Unauthorized')
      bodies.push(await request.json())
      return new HttpResponse(null, { status: 201 })
    }),
  )
  const { router } = await bootApp('/page', page)
  await router.isReady()
  session.refreshes = 0
  session.expireToken()

  const body = { type: 'movie', tmdbId: 693134, tier: 'HD' } as const
  const [first, second, created] = await Promise.all([
    requestsList(),
    requestsList(),
    requestsCreate({ body }),
  ])

  expect(first.data).toEqual([])
  expect(second.data).toEqual([])
  expect(created.response?.status).toBe(201)
  expect(bodies).toEqual([body])
  expect(session.refreshes).toBe(1)
  expect(router.currentRoute.value.path).toBe('/page')
})

test('a refresh the server refuses signs the user out and remembers the page', async () => {
  const session = serveSession({ signedIn: true })
  serveEventStream()
  server.use(handleRequestsList(() => problem(401, 'Unauthorized')))
  const { router } = await bootApp('/page', page)
  await router.isReady()
  session.signedIn = false

  const { response } = await requestsList()

  expect(response?.status).toBe(401)
  const auth = useAuthStore()
  expect(auth.isAuthenticated).toBe(false)
  expect(auth.user).toBeNull()
  await expect.poll(() => router.currentRoute.value.fullPath).toBe('/login?redirect=/page')
})

test('a refresh that gets no answer fails the request but keeps the session', async () => {
  serveSession({ signedIn: true })
  serveEventStream()
  server.use(handleRequestsList(() => problem(401, 'Unauthorized')))
  const { router } = await bootApp('/page', page)
  await router.isReady()
  server.use(handleAuthRefresh(() => problem(503, 'Service Unavailable')))

  const { error } = await requestsList()

  expect(problemMessage(error)).toBe("Can't reach the server. Try again in a moment.")
  expect(useAuthStore().isAuthenticated).toBe(true)
  expect(router.currentRoute.value.path).toBe('/page')
})
