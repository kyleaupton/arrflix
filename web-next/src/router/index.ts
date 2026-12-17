import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { installGuards } from './guards'
import { installPanelScroll, scrollBehavior } from './scroll'
import Home from '@/views/Home.vue'

// Declared here rather than imported, which would keep these pages in a
// production build.
const devPages = import.meta.env.DEV || import.meta.env.MODE === 'phone'

// Pages that aren't built yet. Navigation shows only links that lead somewhere,
// so a production build hides these. Building a page replaces its entry here.
const placeholder = (path: string, title: string, requires?: string): RouteRecordRaw => ({
  path,
  component: () => import('@/views/dev/Placeholder.vue'),
  props: { title },
  meta: { requires },
})
const placeholders: RouteRecordRaw[] = devPages
  ? [
      placeholder('/library', 'Library', 'library.read'),
      placeholder('/search', 'Search', 'library.read'),
      placeholder('/requests', 'Requests', 'requests.view.own'),
      placeholder('/downloads', 'Downloads', 'jobs.read'),
      placeholder('/matching', 'Matching', 'hygiene.read'),
      placeholder('/notifications', 'Notifications'),
    ]
  : []

// Each page needs the permission its own reads need.
const settingsPages: RouteRecordRaw[] = devPages
  ? [
      placeholder('/settings/general', 'General', 'admin.settings.read'),
      placeholder('/settings/users', 'Users', 'admin.users.manage'),
      placeholder('/settings/email', 'Email', 'admin.settings.read'),
      placeholder('/settings/indexers', 'Indexers', 'admin.indexers.read'),
      placeholder('/settings/quality-profiles', 'Quality profiles', 'admin.rules.read'),
      placeholder('/settings/routing', 'Routing', 'admin.rules.read'),
      placeholder('/settings/downloaders', 'Downloaders', 'admin.downloaders.read'),
      placeholder('/settings/name-templates', 'Name templates', 'admin.rules.read'),
      // Everyone can read libraries; only someone who can change them needs the page.
      placeholder('/settings/libraries', 'Libraries', 'library.write'),
    ]
  : []
const preferencesPages: RouteRecordRaw[] = devPages
  ? [
      placeholder('/preferences/notifications', 'Notifications'),
      placeholder('/preferences/devices', 'Devices'),
      placeholder('/preferences/access-tokens', 'Access tokens', 'api_tokens.manage.own'),
      placeholder('/preferences/developer', 'Developer'),
    ]
  : []

// A section opens for anyone who can open at least one of its pages.
function section(path: string, pages: RouteRecordRaw[]): RouteRecordRaw[] {
  if (pages.length === 0) return []
  const keys = pages.map((page) => page.meta?.requires)
  return [
    {
      path,
      component: () => import('@/views/SectionIndex.vue'),
      meta: { requires: keys.includes(undefined) ? undefined : (keys as string[]) },
    },
    ...pages,
  ]
}

export const routes: RouteRecordRaw[] = [
  { path: '/', component: Home },
  { path: '/login', component: () => import('@/views/Login.vue'), meta: { public: true } },
  {
    path: '/setup',
    component: () => import('@/views/Setup.vue'),
    meta: { public: true, setup: true },
  },
  ...placeholders,
  ...section('/settings', settingsPages),
  ...section('/preferences', preferencesPages),
  ...(devPages
    ? [
        {
          path: '/dev/pieces',
          component: () => import('@/views/dev/Pieces.vue'),
          meta: { public: true },
        },
        {
          path: '/dev/phone',
          component: () => import('@/views/dev/Phone.vue'),
        },
        {
          path: '/dev/artwork',
          component: () => import('@/views/dev/Artwork.vue'),
          meta: { artwork: true, place: '/library' },
        },
      ]
    : []),
  { path: '/:path(.*)*', component: () => import('@/views/NotFound.vue') },
]

export const router = createRouter({ history: createWebHistory(), routes, scrollBehavior })
installGuards(router)
installPanelScroll(router)
