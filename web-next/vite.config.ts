import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'
import { theme } from './theme.config.ts'

export default defineConfig({
  plugins: [
    vue(),
    ui({
      // Dark only: index.html sets the class.
      colorMode: false,
      ui: theme,
      icon: {
        // Any icon missing from the bundle is fetched from api.iconify.design at
        // runtime. The scan finds literal names only.
        clientBundle: { scan: { globInclude: ['src/**/*.{vue,ts}'] } },
      },
    }),
  ],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
})
