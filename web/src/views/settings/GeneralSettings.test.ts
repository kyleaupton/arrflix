import { expect, test } from 'vitest'
import { screen, waitFor } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { HttpResponse } from 'msw'
import { handleSettingsList, handleSettingsPatch, handleVersionGet } from '@/client/msw.gen'
import type { SettingsPatchData } from '@/client/types.gen'
import { server } from '@/test/server'
import { operator, renderWithApp } from '@/test/render'
import GeneralSettings from './GeneralSettings.vue'

test('REQ-TOKEN-007: the API access switch saves auth.api_tokens_enabled', async () => {
  const saved: SettingsPatchData['body'][] = []
  server.use(
    handleSettingsList({ body: { 'site.title': '', 'auth.api_tokens_enabled': true } }),
    handleSettingsPatch(async ({ request }) => {
      saved.push(await request.json())
      return new HttpResponse(null, { status: 204 })
    }),
    // The version card isn't under test; let it show its error state.
    handleVersionGet(() =>
      HttpResponse.json({ status: 503, title: 'Service Unavailable' }, { status: 503 }),
    ),
  )
  renderWithApp(GeneralSettings, { viewer: operator })

  const toggle = await screen.findByRole('switch', { name: 'API access' })
  expect(
    screen.getByText(
      'Let people use access tokens for scripts and AI agents (MCP). Turning this off stops every token at once.',
    ),
  ).toBeInTheDocument()
  expect(toggle).toHaveAttribute('aria-checked', 'true')

  await userEvent.click(toggle)

  await waitFor(() =>
    expect(saved).toContainEqual({ key: 'auth.api_tokens_enabled', value: false }),
  )
  expect(toggle).toHaveAttribute('aria-checked', 'false')
})
