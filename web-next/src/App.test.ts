import { expect, test } from 'vitest'
import { screen, waitFor } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { handleAuthMe, handleAuthRefresh, handleBootstrapGet } from '@/client/msw.gen'
import { bootApp, serveSession } from '@/test/app'
import { useAuthStore } from '@/stores/auth'
import { bootstrap, problem } from '@/test/fixtures'
import { serveEventStream } from '@/test/realtime'
import { server } from '@/test/server'

const secret = { path: '/secret', component: { render: () => 'Secret page' } }

async function signIn(password = 'password') {
  await userEvent.type(await screen.findByLabelText(/Email or username/), 'member')
  await userEvent.type(screen.getByLabelText(/Password/), password)
  await userEvent.click(screen.getByRole('button', { name: 'Sign in' }))
}

async function signOut() {
  await userEvent.click(await screen.findByRole('button', { name: 'Account' }))
  await userEvent.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
}

test('a user signs in, stays signed in after a reload, and signs out', async () => {
  serveSession()
  serveEventStream()

  await bootApp()
  await signIn()
  expect(await screen.findByText('member')).toBeInTheDocument()

  await bootApp()
  expect(await screen.findByText('member')).toBeInTheDocument()

  await signOut()
  expect(await screen.findByRole('button', { name: 'Sign in' })).toBeInTheDocument()

  await bootApp()
  expect(await screen.findByRole('button', { name: 'Sign in' })).toBeInTheDocument()
})

test('opening a page while signed out leads to sign-in, then back to that page', async () => {
  serveSession()
  serveEventStream()

  const { router } = await bootApp('/secret?tab=2', [secret])
  await signIn()

  expect(await screen.findByText('Secret page')).toBeInTheDocument()
  expect(router.currentRoute.value.fullPath).toBe('/secret?tab=2')
})

test("a refused sign-in shows the server's message and stays on the page", async () => {
  serveSession()
  await bootApp()
  await signIn('wrong')

  expect(await screen.findByRole('alert')).toHaveTextContent('invalid credentials')
  expect(screen.getByRole('button', { name: 'Sign in' })).toBeEnabled()
})

test.each([
  { permissions: ['jobs.read'], opens: true },
  { permissions: [], opens: false },
])('a page that needs a permission opens only with it: $permissions', async (c) => {
  serveSession({ signedIn: true, me: { permissions: c.permissions } })
  serveEventStream()

  // Declared on the parent, so this also covers a child route inheriting it.
  const { router } = await bootApp('/jobs/list', [
    {
      path: '/jobs',
      meta: { requires: 'jobs.read' },
      children: [{ path: 'list', component: { render: () => 'Jobs page' } }],
    },
  ])

  if (c.opens) {
    expect(await screen.findByText('Jobs page')).toBeInTheDocument()
  } else {
    expect(await screen.findByText('Signed in as')).toBeInTheDocument()
    expect(router.currentRoute.value.path).toBe('/')
  }
})

test('before setup is finished, every page leads to the setup page', async () => {
  serveSession()
  server.use(handleBootstrapGet({ body: bootstrap({ initialized: false }) }))
  await bootApp()

  expect(await screen.findByText("Arrflix isn't set up yet")).toBeInTheDocument()
})

test("the signed-in page shows the connection's state and the latest event", async () => {
  serveSession({ signedIn: true })
  const stream = serveEventStream()
  await bootApp()

  expect(await screen.findByText('connected')).toBeInTheDocument()
  expect(await screen.findByText(/^ready at /)).toBeInTheDocument()

  stream.send('scan_started', {})
  expect(await screen.findByText(/^scan_started at /)).toBeInTheDocument()

  stream.drop()
  expect(await screen.findByText('reconnecting')).toBeInTheDocument()
})

test('the event stream is open only while signed in', async () => {
  serveSession()
  const stream = serveEventStream()
  await bootApp()
  await screen.findByRole('button', { name: 'Sign in' })
  expect(stream.requests).toHaveLength(0)

  await signIn()
  await screen.findByText('connected')
  expect(stream.requests[0].headers.get('Authorization')).toBe('Bearer token-1')

  await signOut()
  await waitFor(() => expect(stream.requests[0].signal.aborted).toBe(true))
})

test('while the server is down the app says so, then opens the page it was asked for', async () => {
  serveSession({ signedIn: true })
  serveEventStream()
  server.use(handleAuthRefresh(() => problem(502, 'Bad Gateway'), { once: true }))
  await bootApp('/secret', [secret])

  expect(await screen.findByText("Can't reach the server")).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Sign in' })).not.toBeInTheDocument()

  await userEvent.click(screen.getByRole('button', { name: 'Try now' }))
  expect(await screen.findByText('Secret page')).toBeInTheDocument()
})

test("signing out clears the user's cached data and forgets their page", async () => {
  serveSession({ signedIn: true })
  serveEventStream()
  const { router, queryClient } = await bootApp()
  await screen.findByText('member')
  queryClient.setQueryData(['requests'], ['theirs'])

  await signOut()

  await screen.findByRole('button', { name: 'Sign in' })
  expect(router.currentRoute.value.fullPath).toBe('/login')
  await waitFor(() => expect(queryClient.getQueryData(['requests'])).toBeUndefined())
})

test('a sign-in whose user details fail to load is not a sign-in', async () => {
  serveSession()
  serveEventStream()
  server.use(handleAuthMe(() => problem(500, 'Internal Server Error')))
  await bootApp()
  await signIn()

  expect(await screen.findByRole('alert')).toHaveTextContent('Internal Server Error')
  expect(useAuthStore().isAuthenticated).toBe(false)
})

test('an address with no page says so and offers a way home', async () => {
  serveSession({ signedIn: true })
  serveEventStream()
  await bootApp('/movie/693134/gone')

  await userEvent.click(await screen.findByRole('link', { name: 'Go to Home' }))
  expect(await screen.findByText('member')).toBeInTheDocument()
})
