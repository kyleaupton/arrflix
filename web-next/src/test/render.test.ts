import { expect, test } from 'vitest'
import { screen } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import { useRoute } from 'vue-router'
import { useToast } from '@nuxt/ui/composables'
import { h } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { operator, renderWithApp } from './render'

test('a rendered page gets its route, its viewer and a working UApp', async () => {
  renderWithApp(
    {
      setup() {
        const route = useRoute()
        const auth = useAuthStore()
        const toast = useToast()
        return () =>
          h(
            'button',
            { onClick: () => toast.add({ title: 'Saved' }) },
            `${route.params.id} ${auth.can('jobs.manage')}`,
          )
      },
    },
    { viewer: operator, route: { path: '/movie/:id', at: '/movie/7' } },
  )

  await userEvent.click(await screen.findByRole('button', { name: '7 true' }))
  expect((await screen.findAllByText('Saved')).length).toBeGreaterThan(0)
})
