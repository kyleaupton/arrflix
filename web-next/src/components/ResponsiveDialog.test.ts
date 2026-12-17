import { afterEach, expect, test, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import userEvent from '@testing-library/user-event'
import { screen } from '@testing-library/vue'
import { renderWithApp } from '@/test/render'
import ResponsiveDialog from './ResponsiveDialog.vue'

function screenWidth(narrow: boolean) {
  const query = Object.assign(new EventTarget(), { matches: narrow, media: '' })
  vi.stubGlobal('matchMedia', () => query)
  return (next: boolean) => {
    query.matches = next
    query.dispatchEvent(Object.assign(new Event('change'), { matches: next }))
  }
}
afterEach(() => vi.unstubAllGlobals())

const Page = defineComponent({
  render: () =>
    h(
      ResponsiveDialog,
      { title: 'Request' },
      { trigger: () => h('button', 'Open'), default: () => h('input', { 'aria-label': 'Note' }) },
    ),
})
const isSheet = () => screen.getByRole('dialog').hasAttribute('data-vaul-drawer')

test.each([
  ['a dialog on a wide screen', false],
  ['a sheet on a phone', true],
])('opens as %s', async (_, narrow) => {
  screenWidth(narrow)
  renderWithApp(Page)
  await userEvent.click(screen.getByRole('button', { name: 'Open' }))
  expect(await screen.findByRole('dialog', { name: 'Request' })).toBeInTheDocument()
  expect(isSheet()).toBe(narrow)
})

test('turning the phone while it is open keeps what was typed', async () => {
  const turn = screenWidth(true)
  renderWithApp(Page)
  await userEvent.click(screen.getByRole('button', { name: 'Open' }))
  await userEvent.type(await screen.findByLabelText('Note'), 'extended cut')
  turn(false)
  await new Promise((resolve) => setTimeout(resolve))
  expect(screen.getByLabelText('Note')).toHaveValue('extended cut')
  expect(isSheet()).toBe(true)
})
