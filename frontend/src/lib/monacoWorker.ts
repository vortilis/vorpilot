/**
 * Monaco Editor Worker Configuration
 *
 * Configures Monaco environment for Vite builds: starts Monaco's editor worker
 * (diff computation, links, word suggestions) through Vite's `?worker`
 * bundling. The tokenizers run on the main thread.
 *
 * IMPORTANT: Import monaco from this file, not directly from 'monaco-editor'.
 * This ensures workers are configured before any editor instance is created.
 *
 * Only what the app uses, through Monaco's tree-shakeable entries: the editor
 * API (`monaco-editor/editor`), its built-in features (find, folding, hover,
 * diff, context menu, history: `features/register.all`) and two tokenizers:
 * YAML for every editor, markdown for a Helm chart's README (its fenced YAML
 * blocks are highlighted as YAML, other fences stay plain). Each tokenizer
 * imported here is also listed in vite.config.ts `optimizeDeps.include`.
 * `features/register.all` leaves out a few contributions that only
 * the package entry adds (Paste As, Move Selected Text, document semantic
 * tokens, marker selection status, structural diff); none is used here. The package entry would add some 80 tokenizers, the LSP client
 * and the TypeScript, CSS, HTML and JSON services with their workers, none of
 * which run here (getWorker only starts the editor worker). Importing the
 * package itself is refused by eslint for this reason.
 *
 * The package maps `monaco-editor/<path>` to `esm/vs/<path>.js`: a path that
 * spells out `esm/vs/` does not resolve.
 */

import * as monaco from 'monaco-editor/editor'
import 'monaco-editor/features/register.all'
import 'monaco-editor/languages/definitions/yaml/register'
import 'monaco-editor/languages/definitions/markdown/register'
import EditorWorker from 'monaco-editor/editor/editor.worker?worker'
import { registerMonacoForProbe } from './leakProbe'

// Configure Monaco environment for Vite
self.MonacoEnvironment = {
  getWorker(_workerId: string, _label: string) {
    // Use Vite's ?worker import for proper bundling
    return new EditorWorker()
  },
}

// Let window.__vorpLeakProbe count models and editors without the
// probe importing — and so loading — the editor itself
registerMonacoForProbe(monaco)

export { monaco }
