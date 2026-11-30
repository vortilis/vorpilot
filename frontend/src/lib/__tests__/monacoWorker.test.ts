/**
 * monacoWorker.test.ts — the languages the editor knows: lib/monacoWorker.ts
 * imports the YAML and markdown tokenizers and nothing else, and every one it
 * imports is pre-bundled with the editor by Vite's dev server
 * (optimizeDeps.include): one it finds only at run time is bundled apart and
 * reloads the page in `wails dev`. Read from the sources: loading the editor
 * itself takes seconds, and type-check and the build already resolve the paths.
 */
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, test } from 'vitest'

const read = (rel: string) => readFileSync(resolve(__dirname, rel), 'utf8')
const registerRe = /['"](monaco-editor\/languages\/definitions\/[\w-]+\/register)['"]/g
const registrations = (source: string) => [...source.matchAll(registerRe)].map((m) => m[1]).sort()

describe('monacoWorker languages', () => {
  test('imports the YAML and markdown tokenizers only', () => {
    expect(registrations(read('../monacoWorker.ts'))).toEqual([
      'monaco-editor/languages/definitions/markdown/register',
      'monaco-editor/languages/definitions/yaml/register',
    ])
  })

  test('every tokenizer it imports is in optimizeDeps.include', () => {
    expect(registrations(read('../../../vite.config.ts'))).toEqual(registrations(read('../monacoWorker.ts')))
  })
})
