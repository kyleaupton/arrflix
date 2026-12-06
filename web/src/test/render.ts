import { defineComponent, h, type Component } from 'vue'
import { render } from '@testing-library/vue'
import { createPinia, setActivePinia } from 'pinia'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import { RouterView, createMemoryHistory, createRouter } from 'vue-router'
import DialogContainer from '@/components/DialogContainer.vue'
import { installRealtime } from '@/realtime/bindings'
import { useAuthStore, type Perspective } from '@/stores/auth'
import { useDialogStore } from '@/stores/dialog'

/**
 * The signed-in user a render runs as. `roles` and `perspective` default to a
 * role-less requester look, so a viewer that only states keys tests a key gate.
 */
export interface Viewer {
  sub: string
  roles?: string[]
  perspective?: Perspective
  permissions: string[]
}

/** A requester: may view, create and withdraw their own requests. */
export const requester: Viewer = {
  sub: '00000000-0000-0000-0000-000000000001',
  roles: ['requester'],
  perspective: 'requester',
  permissions: ['requests.view.own', 'requests.cancel.own', 'requests.create:movie:hd'],
}

/** An admin: the operator look and the admin keys the shared screens read. */
export const operator: Viewer = {
  sub: '00000000-0000-0000-0000-000000000002',
  roles: ['admin'],
  perspective: 'operator',
  permissions: [
    'jobs.read',
    'jobs.manage',
    'requests.view.own',
    'requests.view.any',
    'requests.cancel.own',
    'requests.cancel.any',
    'requests.approve:movie',
    'requests.approve:series',
    'requests.deny:movie',
    'requests.deny:series',
    'requests.create:movie:hd',
    'requests.create:movie:4k',
    'requests.create:series:hd',
    'requests.create:series:4k',
    'requests.auto_approve:movie:hd',
    'requests.auto_approve:movie:4k',
    'requests.auto_approve:series:hd',
    'requests.auto_approve:series:4k',
    'tracking.create.own',
    'tracking.create.any',
    'tracking.cancel.own',
    'tracking.cancel.any',
    'admin.users.manage',
    'admin.settings.read',
  ],
}

/**
 * Renders a component the way the app hosts it: fresh Pinia and TanStack Query
 * instances, a router, the signed-in viewer, and the dialog container that
 * `useModal()` dialogs render into. Every API call goes through MSW, so declare
 * the responses the component needs with `server.use(...)` first.
 *
 * The render is signed in: the viewer is set and the auth store holds an access
 * token, which is what gates signed-in-only queries. `signedIn: false` renders
 * with the viewer but no token.
 *
 * `realtime` installs the app's realtime bindings on this render's query
 * client, as `main.ts` does. Pair it with `@/test/realtime` to deliver events.
 * The bindings register on the realtime module's listener registry, which lives
 * for the whole test file, so use it in at most one test per file.
 *
 * `route` mounts a page that reads its params, e.g. `{ path: '/movie/:id', at:
 * '/movie/693134' }`: the component becomes that route's view and the router
 * navigates to `at`, so the page appears once navigation settles — find it
 * with `findBy*`.
 */
export function renderWithApp(
  component: Component,
  options: {
    props?: Record<string, unknown>
    viewer?: Viewer
    signedIn?: boolean
    realtime?: boolean
    route?: { path: string; at: string }
  } = {},
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const viewer = options.viewer ?? requester
  const auth = useAuthStore()
  auth.user = {
    sub: viewer.sub,
    roles: viewer.roles ?? [],
    perspective: viewer.perspective ?? 'requester',
    permissions: viewer.permissions,
  }
  if (options.signedIn ?? true) auth.token = 'test-token'

  // The dialog list is module state shared by every test in the file.
  useDialogStore().closeAll()

  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  if (options.realtime) installRealtime(queryClient)
  const route = options.route
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      ...(route ? [{ path: route.path, component, props: () => options.props ?? {} }] : []),
      { path: '/:pathMatch(.*)*', component: { render: () => null } },
    ],
  })

  const Host = defineComponent({
    render: () => [route ? h(RouterView) : h(component, options.props), h(DialogContainer)],
  })

  const result = render(Host, {
    global: { plugins: [pinia, [VueQueryPlugin, { queryClient }], router] },
  })
  // After mount: installing the router starts its own initial navigation, which
  // would supersede one pushed earlier.
  if (route) void router.push(route.at)
  return result
}
