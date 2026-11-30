/**
 * vitest.config.ts — unit tests of the frontend.
 *
 * src/enterprise is an extension's overlay (a development symlink): the
 * core's default run excludes its tests, and VORP_SE_TESTS=1 runs only them (the
 * extension's own test run). Through the link, files resolve as if they were here
 * (preserveSymlinks), or its files would look for node_modules next to its checkout —
 * this matters for the core's run too: the extension loader (extensions/load.ts) globs
 * src/enterprise/index.ts.
 *
 * In CI (CI set, as GitHub and Gitea Actions do) a test gets 20 s instead of 5: a CI
 * runner shares its cores with other jobs (an image build next to vitest), and the
 * heavier tests then pass 5 s without being wrong.
 */
import fs from 'fs'
import path from 'path'
import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'

const enterpriseTests = process.env.VORP_SE_TESTS === '1'
const enterpriseIsLink = (() => {
  try {
    return fs.lstatSync(path.resolve(__dirname, 'src/enterprise')).isSymbolicLink()
  } catch {
    return false
  }
})()

export default defineConfig({
  plugins: [vue()],
  test: {
    environment: 'happy-dom',
    globals: true,
    setupFiles: ['./src/test/setup.ts'],
    testTimeout: process.env.CI ? 20_000 : 5_000,
    include: enterpriseTests ? ['src/enterprise/**/*.{test,spec}.{ts,tsx}'] : ['src/**/*.{test,spec}.{ts,tsx}'],
    exclude: ['node_modules', 'dist', 'dist-web', ...(enterpriseTests ? [] : ['src/enterprise/**'])],
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
    preserveSymlinks: enterpriseIsLink,
  },
})
