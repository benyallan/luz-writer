import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// https://vite.dev/config/
export default defineConfig({
  plugins: [vue()],
  server: { fs: { allow: ['..'] } }, // the license texts of AboutDialog.vue
})
