import { fileURLToPath, URL } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'
import ui from '@nuxt/ui/vite'

export default defineConfig({
  plugins: [
    vue(),
    ui({
      // Dark only: index.html sets the class.
      colorMode: false,
      icon: {
        // Any icon missing from the bundle is fetched from api.iconify.design at
        // runtime. The scan reads literal names in .vue files only, so an icon
        // named in a .ts file has to be listed under `icons` here.
        clientBundle: { scan: true },
      },
    }),
  ],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
})
