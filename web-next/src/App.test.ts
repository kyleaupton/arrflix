import { expect, test } from 'vitest'
import { render, screen } from '@testing-library/vue'
import ui from '@nuxt/ui/vue-plugin'
import App from './App.vue'
import { router } from './router'

// setup.ts fails a test that makes an undeclared request, so this also catches
// an icon being fetched instead of read from the bundle.
test('the home page shows a button with a bundled icon', async () => {
  render(App, { global: { plugins: [router, ui] } })

  const button = await screen.findByRole('button', { name: 'The new app is running' })
  expect(button.querySelector('svg path')).toBeInTheDocument()
})
