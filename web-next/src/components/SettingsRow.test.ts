import { expect, test } from 'vitest'
import { defineComponent, h } from 'vue'
import { screen } from '@testing-library/vue'
import USwitch from '@nuxt/ui/components/Switch.vue'
import { renderWithApp } from '@/test/render'
import SettingsRow from './SettingsRow.vue'

test('the label and description belong to the control', () => {
  const Page = defineComponent({
    render: () =>
      h(SettingsRow, { label: 'API access', description: 'Turns every token off.' }, () =>
        h(USwitch),
      ),
  })
  renderWithApp(Page)
  expect(screen.getByRole('switch', { name: 'API access' })).toHaveAccessibleDescription(
    'Turns every token off.',
  )
})
