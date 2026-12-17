import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'
import { VitePWA } from 'vite-plugin-pwa'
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
    VitePWA({
      strategies: 'injectManifest',
      srcDir: 'src',
      filename: 'sw.ts',
      // Registered in src/composables/useServiceWorker.ts.
      injectRegister: false,
      injectManifest: { globPatterns: ['**/*.{js,css,html,svg,png,woff2}'] },
      manifest: {
        id: '/',
        name: 'Arrflix',
        short_name: 'Arrflix',
        description: 'Request, download and organise movies and series',
        display: 'standalone',
        start_url: '/',
        theme_color: '#0f1113',
        background_color: '#0f1113',
        icons: [
          { src: '/pwa-192x192.png', sizes: '192x192', type: 'image/png' },
          { src: '/pwa-512x512.png', sizes: '512x512', type: 'image/png' },
          {
            src: '/maskable-icon-512x512.png',
            sizes: '512x512',
            type: 'image/png',
            purpose: 'maskable',
          },
        ],
      },
    }),
  ],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
})
