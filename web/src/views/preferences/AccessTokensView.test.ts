import { expect, test } from 'vitest'
import { screen, waitFor, within } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { HttpResponse } from 'msw'
import {
  handleApiTokensCreate,
  handleApiTokensList,
  handleApiTokensRename,
  handleApiTokensRevoke,
  handleApiTokensRevokeAll,
  handleSettingsList,
} from '@/client/msw.gen'
import type { ApiToken, ApiTokensCreateInputBody } from '@/client/types.gen'
import { server } from '@/test/server'
import { renderWithApp, type Viewer } from '@/test/render'
import { apiToken } from '@/test/fixtures'
import AccessTokensView from './AccessTokensView.vue'
import PreferencesLayout from './PreferencesLayout.vue'

const owner: Viewer = {
  sub: '00000000-0000-0000-0000-000000000002',
  roles: ['admin'],
  perspective: 'operator',
  permissions: ['api_tokens.manage.own', 'admin.settings.read'],
}

const SECRET = 'arrflix_pat_50000000000000000000000000000009_s3cr3t'

// The list answers from `tokens`, so a test changes server state by mutating it.
function serveTokens(tokens: ApiToken[], apiAccess = true) {
  server.use(
    handleApiTokensList(() => HttpResponse.json(tokens)),
    handleSettingsList({ body: { 'auth.api_tokens_enabled': apiAccess } }),
  )
}

function row(name: string): HTMLElement {
  return screen.getByText(name).closest('li')!
}

test('REQ-TOKEN-007: create shows the token once, and it is gone after the dialog closes', async () => {
  const tokens: ApiToken[] = []
  const sent: ApiTokensCreateInputBody[] = []
  serveTokens(tokens)
  server.use(
    handleApiTokensCreate(async ({ request }) => {
      const body = await request.json()
      sent.push(body)
      const made = apiToken({ id: '50000000-0000-0000-0000-000000000009', name: body.name })
      tokens.push(made)
      return HttpResponse.json({ ...made, token: SECRET }, { status: 201 })
    }),
  )
  renderWithApp(AccessTokensView, { viewer: owner })

  await screen.findByText('You have no access tokens.')
  await userEvent.click(screen.getByRole('button', { name: 'Create token' }))
  let dialog = await screen.findByRole('dialog')
  await userEvent.type(within(dialog).getByLabelText('Name'), 'Claude')
  await userEvent.click(within(dialog).getByRole('button', { name: 'Create' }))

  expect(await within(dialog).findByRole('textbox', { name: 'Access token' })).toHaveValue(SECRET)
  expect(within(dialog).getByText("You won't see this token again.")).toBeInTheDocument()
  expect(within(dialog).getByRole('button', { name: /copy/i })).toBeInTheDocument()
  expect(sent).toEqual([{ name: 'Claude', preset: 'read_only', expiresIn: 'never' }])

  await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(await screen.findByText('Claude')).toBeInTheDocument()
  expect(screen.queryByDisplayValue(SECRET)).toBeNull()

  await userEvent.click(screen.getByRole('button', { name: 'Create token' }))
  dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByLabelText('Name')).toHaveValue('')
  expect(within(dialog).queryByDisplayValue(SECRET)).toBeNull()
  expect(document.body.textContent).not.toContain(SECRET)
})

test('REQ-TOKEN-007: the dialog offers three presets and creates a rules token', async () => {
  const tokens: ApiToken[] = []
  const sent: ApiTokensCreateInputBody[] = []
  serveTokens(tokens)
  server.use(
    handleApiTokensCreate(async ({ request }) => {
      const body = await request.json()
      sent.push(body)
      const made = apiToken({
        id: '50000000-0000-0000-0000-000000000009',
        name: body.name,
        preset: body.preset,
      })
      tokens.push(made)
      return HttpResponse.json({ ...made, token: SECRET }, { status: 201 })
    }),
  )
  renderWithApp(AccessTokensView, { viewer: owner })

  await screen.findByText('You have no access tokens.')
  await userEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog')
  await userEvent.type(within(dialog).getByLabelText('Name'), 'Rules agent')

  const preset = within(dialog).getByRole('combobox', { name: 'Preset' })
  expect(preset).toHaveTextContent('Read-only')
  expect(within(dialog).getByText('Can see everything, change nothing.')).toBeInTheDocument()

  // Opened from the keyboard: jsdom lacks the pointer-capture API Reka's
  // pointer path calls.
  preset.focus()
  await userEvent.keyboard('{Enter}')
  const listbox = await screen.findByRole('listbox')
  expect(
    within(listbox)
      .getAllByRole('option')
      .map((o) => o.textContent?.trim()),
  ).toEqual(['Read-only', 'Rules', 'Full'])
  ;(await screen.findByRole('option', { name: 'Rules' })).focus()
  await userEvent.keyboard('{Enter}')
  await waitFor(() => expect(preset).toHaveTextContent('Rules'))
  expect(
    within(dialog).getByText('Can see everything, and change quality, routing and naming rules.'),
  ).toBeInTheDocument()

  await userEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  expect(await within(dialog).findByRole('textbox', { name: 'Access token' })).toHaveValue(SECRET)
  expect(sent).toEqual([{ name: 'Rules agent', preset: 'rules', expiresIn: 'never' }])

  await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(within(row('Rules agent')).getByText('Rules')).toBeInTheDocument()
})

test('REQ-TOKEN-007: the list renders active, revoked and expired tokens', async () => {
  serveTokens([
    apiToken({
      id: '50000000-0000-0000-0000-000000000001',
      name: 'Claude',
      preset: 'full',
      lastUsedAt: '2026-11-20T12:00:00Z',
      expiresAt: '2027-11-01T12:00:00Z',
    }),
    apiToken({
      id: '50000000-0000-0000-0000-000000000002',
      name: 'Old script',
      status: 'revoked',
      revokedAt: '2026-11-10T12:00:00Z',
    }),
    apiToken({
      id: '50000000-0000-0000-0000-000000000003',
      name: 'Home Assistant',
      status: 'expired',
      expiresAt: '2026-11-15T12:00:00Z',
    }),
  ])
  renderWithApp(AccessTokensView, { viewer: owner })

  await screen.findByText('Claude')
  const active = row('Claude')
  expect(within(active).getByText('Full')).toBeInTheDocument()
  expect(active).not.toHaveClass('opacity-60')
  expect(within(active).getByRole('button', { name: 'Revoke Claude' })).toBeInTheDocument()
  expect(within(active).getByRole('button', { name: 'Rename Claude' })).toBeInTheDocument()

  const revoked = row('Old script')
  expect(within(revoked).getByText('Read-only')).toBeInTheDocument()
  expect(within(revoked).getByText('Revoked')).toBeInTheDocument()
  expect(within(revoked).getByText(/Last used\s+Never/)).toBeInTheDocument()
  expect(revoked).toHaveClass('opacity-60')
  expect(within(revoked).queryByRole('button')).toBeNull()

  const expired = row('Home Assistant')
  expect(within(expired).getByText('Expired')).toBeInTheDocument()
  expect(expired).toHaveClass('opacity-60')
  expect(within(expired).queryByRole('button')).toBeNull()
})

test('REQ-TOKEN-007: revoke asks first, calls the API and updates the list', async () => {
  const tokens = [apiToken({ name: 'Claude' })]
  const revoked: string[] = []
  serveTokens(tokens)
  server.use(
    handleApiTokensRevoke(({ params }) => {
      revoked.push(params.id)
      tokens[0] = { ...tokens[0]!, status: 'revoked', revokedAt: '2026-12-01T12:00:00Z' }
      return new HttpResponse(null, { status: 204 })
    }),
  )
  renderWithApp(AccessTokensView, { viewer: owner })

  await userEvent.click(await screen.findByRole('button', { name: 'Revoke Claude' }))
  const dialog = await screen.findByRole('dialog')
  await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))

  await waitFor(() => expect(revoked).toEqual([tokens[0]!.id]))
  expect(await within(row('Claude')).findByText('Revoked')).toBeInTheDocument()
  expect(screen.queryByRole('button', { name: 'Revoke Claude' })).toBeNull()
})

test('REQ-TOKEN-007: revoke all asks first, calls the API and updates the list', async () => {
  const tokens = [
    apiToken({ id: '50000000-0000-0000-0000-000000000001', name: 'Claude' }),
    apiToken({ id: '50000000-0000-0000-0000-000000000002', name: 'Home Assistant' }),
  ]
  let calls = 0
  serveTokens(tokens)
  server.use(
    handleApiTokensRevokeAll(() => {
      calls++
      tokens.forEach((t, i) => (tokens[i] = { ...t, status: 'revoked' }))
      return new HttpResponse(null, { status: 204 })
    }),
  )
  renderWithApp(AccessTokensView, { viewer: owner })

  await userEvent.click(await screen.findByRole('button', { name: 'Revoke all' }))
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText(/Revoke all of your access tokens\?/)).toBeInTheDocument()
  await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke all' }))

  await waitFor(() => expect(calls).toBe(1))
  expect(await within(row('Claude')).findByText('Revoked')).toBeInTheDocument()
  expect(within(row('Home Assistant')).getByText('Revoked')).toBeInTheDocument()
  // Nothing left to revoke.
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Revoke all' })).toBeNull())
})

test('REQ-TOKEN-007: rename edits the name in place and saves it', async () => {
  const tokens = [apiToken({ name: 'Claude' })]
  const renamed: Array<{ id: string; name: string }> = []
  serveTokens(tokens)
  server.use(
    handleApiTokensRename(async ({ params, request }) => {
      const { name } = await request.json()
      renamed.push({ id: params.id, name })
      tokens[0] = { ...tokens[0]!, name }
      return HttpResponse.json(tokens[0])
    }),
  )
  renderWithApp(AccessTokensView, { viewer: owner })

  await userEvent.click(await screen.findByRole('button', { name: 'Rename Claude' }))
  const input = screen.getByRole('textbox', { name: 'New name for Claude' })
  await userEvent.clear(input)
  await userEvent.type(input, 'Claude Desktop')
  await userEvent.click(screen.getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(renamed).toEqual([{ id: tokens[0]!.id, name: 'Claude Desktop' }]))
  expect(await screen.findByText('Claude Desktop')).toBeInTheDocument()
  expect(screen.queryByRole('textbox', { name: /New name/ })).toBeNull()
})

test('REQ-TOKEN-007: with API access off, the notice shows, Create is disabled and tokens stay listed', async () => {
  serveTokens([apiToken({ name: 'Claude' })], false)
  renderWithApp(AccessTokensView, { viewer: owner })

  expect(
    await screen.findByText(
      'API access is turned off. An admin can turn it on in Settings ▸ General.',
    ),
  ).toBeInTheDocument()
  expect(screen.getByRole('button', { name: 'Create token' })).toBeDisabled()
  expect(screen.getByText('Claude')).toBeInTheDocument()
})

test('REQ-TOKEN-007: with API access on, there is no notice and Create is enabled', async () => {
  serveTokens([], true)
  renderWithApp(AccessTokensView, { viewer: owner })

  await screen.findByText('You have no access tokens.')
  await waitFor(() => expect(screen.getByRole('button', { name: 'Create token' })).toBeEnabled())
  expect(screen.queryByText(/API access is turned off/)).toBeNull()
})

test('REQ-TOKEN-007: the Access tokens section is shown only to holders of api_tokens.manage.own', async () => {
  const { unmount } = renderWithApp(PreferencesLayout, {
    viewer: { sub: owner.sub, permissions: [] },
  })
  expect(await screen.findByRole('link', { name: /Devices/ })).toBeInTheDocument()
  expect(screen.queryByRole('link', { name: /Access tokens/ })).toBeNull()
  unmount()

  renderWithApp(PreferencesLayout, { viewer: owner })
  expect(await screen.findByRole('link', { name: /Access tokens/ })).toHaveAttribute(
    'href',
    '/preferences/access-tokens',
  )
})
