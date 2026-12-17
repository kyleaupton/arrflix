import './main.css'

import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { QueryClient, VueQueryPlugin } from '@tanstack/vue-query'
import ui from '@nuxt/ui/vue-plugin'
import App from './App.vue'
import { installAuthInterceptor } from './lib/authInterceptor'
import { startSession } from './lib/startSession'
import { installRealtime } from './realtime/bindings'
import { router } from './router'

// The realtime bindings keep the volatile state (jobs, wants) live, so staleTime
// only affects the other reads: it stops every navigation and window focus from
// refetching data seconds old. Focus still refetches what is stale, so changes
// made by someone else land.
const queryClient = new QueryClient({
  defaultOptions: { queries: { staleTime: 30_000 } },
})

const app = createApp(App)
app.use(createPinia())
app.use(router)
// Shared with the realtime bindings, so events write the cache components read.
app.use(VueQueryPlugin, { queryClient })
app.use(ui)

installRealtime(queryClient)
installAuthInterceptor()

await startSession()
app.mount('#app')
