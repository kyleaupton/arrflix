import { createRouter, createWebHistory, type RouteRecordRaw } from 'vue-router'
import { installGuards } from './guards'
import Home from '@/views/Home.vue'

export const routes: RouteRecordRaw[] = [
  { path: '/', component: Home },
  { path: '/login', component: () => import('@/views/Login.vue'), meta: { public: true } },
  {
    path: '/setup',
    component: () => import('@/views/Setup.vue'),
    meta: { public: true, setup: true },
  },
  ...(import.meta.env.DEV
    ? [
        {
          path: '/dev/pieces',
          component: () => import('@/views/dev/Pieces.vue'),
          meta: { public: true },
        },
      ]
    : []),
]

export const router = createRouter({ history: createWebHistory(), routes })
installGuards(router)
