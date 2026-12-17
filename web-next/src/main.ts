import './main.css'

import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { VueQueryPlugin } from '@tanstack/vue-query'
import ui from '@nuxt/ui/vue-plugin'
import App from './App.vue'
import { router } from './router'

createApp(App).use(createPinia()).use(router).use(VueQueryPlugin).use(ui).mount('#app')
