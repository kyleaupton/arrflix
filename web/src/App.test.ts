import { defineComponent, h } from 'vue'
import { expect, test, vi } from 'vitest'
import { render, screen } from '@testing-library/vue'
import { createPinia, setActivePinia } from 'pinia'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { createMemoryHistory, createRouter } from 'vue-router'
import App from '@/App.vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { requester } from '@/test/render'

// The PWA registration is a Vite-plugin virtual module, and the navbar and the
// realtime stream reach for the API; none of them bear on the layout chrome.
vi.mock('@/composables/usePwaUpdate', async () => {
  const { ref } = await import('vue')
  return { usePwaUpdate: () => ({ needRefresh: ref(false), applyUpdate: async () => {} }) }
})
vi.mock('@/realtime/connection', () => ({ connect: () => {}, reset: () => {} }))
vi.mock('@/layouts/ImmersiveLayout.vue', async () => {
  const { defineComponent, h } = await import('vue')
  return {
    default: defineComponent({
      props: { navbarOpaque: Boolean },
      setup:
        (props, { slots }) =>
        () =>
          h('div', { 'data-navbar-opaque': String(props.navbarOpaque) }, slots.default?.()),
    }),
  }
})

test('logging in lands on an immersive route full-bleed, with no further navigation', async () => {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAppStore().isReady = true

  const Login = defineComponent({ render: () => h('p', 'Sign in') })
  const Home = defineComponent({ render: () => h('p', 'Home page') })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/login', component: Login, meta: { public: true, layout: 'auth' } },
      { path: '/', component: Home, meta: { layout: 'immersive' } },
    ],
  })
  await router.push('/login')

  render(App, {
    global: {
      plugins: [pinia, [VueQueryPlugin, { queryClient: new QueryClient() }], router],
      // The real <Transition>, so its hooks run as they do in the app.
      stubs: { transition: false },
    },
  })
  await screen.findByText('Sign in')

  // What a successful sign-in does: the session appears, then Login.vue replaces
  // the route with the signed-in target.
  const auth = useAuthStore()
  auth.token = 'access-token'
  auth.user = {
    sub: requester.sub,
    roles: requester.roles ?? [],
    perspective: requester.perspective ?? 'requester',
    permissions: requester.permissions,
  }
  await router.replace('/')

  const home = await screen.findByText('Home page')
  const chrome = home.closest('[data-navbar-opaque]')
  expect(chrome).toHaveAttribute('data-navbar-opaque', 'false')
  expect(home.parentElement).not.toHaveClass('px-4')
  expect(home.parentElement?.className ?? '').toBe('')
})
