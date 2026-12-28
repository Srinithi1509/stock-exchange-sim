import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// During development the browser talks only to Vite (http://localhost:5173).
// Vite forwards REST calls and the WebSocket to the Go exchange on :8080.
// To the browser everything comes from ONE origin, so we need no CORS
// headers. (Later, in Docker, nginx will do the same job.)
export default defineConfig({
  plugins: [vue()],
  server: {
    proxy: {
      '/api': 'http://localhost:8080',
      '/ws': { target: 'ws://localhost:8080', ws: true },
    },
  },
})
