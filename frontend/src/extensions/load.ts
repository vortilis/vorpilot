/**
 * load.ts — finds the extension laid into this tree at build time.
 *
 * An extension places its frontend at src/enterprise/ (a development link or a
 * copy for its build) with one entry, index.ts, whose default export is
 * the FrontendExtension. Without it the glob is empty and the core runs alone.
 * This glob is the core's only way into that directory. Only the web build reads
 * it: every other build replaces this module by "no extension" (vite.config.ts,
 * coreOnlyOutsideWeb) — a stub with the same exports: change both
 * together.
 */
import type { FrontendExtension } from './types'

const found = import.meta.glob<{ default: FrontendExtension }>('../enterprise/index.ts', { eager: true })

/** The laid-in extension, or null when the core is built alone. */
export function laidInExtension(): FrontendExtension | null {
  const module = Object.values(found)[0]
  return module?.default ?? null
}
