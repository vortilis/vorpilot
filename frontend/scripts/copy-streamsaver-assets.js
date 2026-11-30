// copy-streamsaver-assets.js — copies StreamSaver.js SW assets to public/
// Run automatically after npm install via "postinstall" hook.
// Wrapped in try/catch to avoid breaking npm install if streamsaver is missing.
import { copyFileSync, mkdirSync, existsSync } from 'fs'
import { resolve, dirname } from 'path'
import { fileURLToPath } from 'url'

const __dirname = dirname(fileURLToPath(import.meta.url))
const srcDir = resolve(__dirname, '../node_modules/streamsaver')
const destDir = resolve(__dirname, '../public')

try {
  if (!existsSync(srcDir)) {
    console.warn('[postinstall] streamsaver not found in node_modules, skipping asset copy')
    process.exit(0)
  }
  mkdirSync(destDir, { recursive: true })
  copyFileSync(resolve(srcDir, 'mitm.html'), resolve(destDir, 'mitm.html'))
  copyFileSync(resolve(srcDir, 'sw.js'), resolve(destDir, 'sw.js'))
  console.log('[postinstall] StreamSaver assets copied to public/')
} catch (e) {
  console.warn('[postinstall] Failed to copy StreamSaver assets, skipping:', e.message)
}
