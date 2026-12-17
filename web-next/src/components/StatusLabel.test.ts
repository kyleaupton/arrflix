import { expect, test } from 'vitest'
import { screen } from '@testing-library/vue'
import { renderWithApp } from '@/test/render'
import StatusLabel from './StatusLabel.vue'

test.each([
  [{ state: 'downloading' }, 'Downloading'],
  [{ state: 'downloading', label: 'Downloading, 1 min left' }, 'Downloading, 1 min left'],
  [{ state: 'a_state_added_later' }, 'Unknown'],
])('%o reads "%s"', (props, text) => {
  renderWithApp(StatusLabel, { props })
  expect(screen.getByText(text)).toBeInTheDocument()
})
