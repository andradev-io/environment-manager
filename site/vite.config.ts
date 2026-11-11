import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

// base "./": relative asset URLs, so the build works under /environment-manager/ on github.io and on a custom domain.
export default defineConfig({
  base: './',
  plugins: [react()],
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts', 'src/**/*.test.tsx'],
  },
})
