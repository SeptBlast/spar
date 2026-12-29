import path from 'node:path'
import tailwindcss from '@tailwindcss/vite'
import react from '@vitejs/plugin-react'
import type { Plugin } from 'vite'
import { defineConfig } from 'vitest/config'

// Content-Security-Policy for the bundled desktop app. Everything is served
// from the Wails asset server ('self'); Wails injects only same-origin
// /wails/*.js scripts, and Go→JS calls are evaluated natively (not subject
// to CSP). Inline styles are needed by Radix and Monaco. Monaco workers are
// same-origin files: src/lib/monaco.ts supplies getWorker, so Monaco never
// falls back to its blob: workers.
const CSP = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "font-src 'self' data:",
  "worker-src 'self'",
  "connect-src 'self'",
  "base-uri 'none'",
  "object-src 'none'",
  "form-action 'none'",
].join('; ')

// Build only: the dev server needs inline scripts and a websocket for HMR.
function csp(): Plugin {
  return {
    name: 'spar-csp',
    apply: 'build',
    transformIndexHtml: {
      order: 'pre',
      handler: () => [
        {
          tag: 'meta',
          attrs: { 'http-equiv': 'Content-Security-Policy', content: CSP },
          injectTo: 'head-prepend',
        },
      ],
    },
  }
}

// Desktop mode loads only bundled assets: no CDN, Monaco is bundled locally
// (see src/lib/monaco.ts). base './' keeps asset URLs relative for the
// Wails asset server.
export default defineConfig({
  base: './',
  plugins: [csp(), react(), tailwindcss()],
  resolve: {
    alias: { '@': path.resolve(import.meta.dirname, './src') },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    chunkSizeWarningLimit: 8000,
  },
  test: {
    environment: 'jsdom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    include: ['src/**/*.test.{ts,tsx}'],
    // color.test.ts reads the theme tokens from styles.css?raw; CSS outside
    // this list is stubbed to an empty string under Vitest.
    css: { include: [/src\/styles\.css/] },
    // `npm run test:coverage` writes coverage/lcov.info for SonarQube Cloud.
    coverage: {
      provider: 'v8',
      reporter: ['lcov', 'text-summary'],
      include: ['src/**/*.{ts,tsx}'],
      exclude: ['src/**/*.test.{ts,tsx}', 'src/test/**', 'src/wailsjs/**'],
    },
  },
})
