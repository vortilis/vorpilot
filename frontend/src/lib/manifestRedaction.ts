/**
 * manifestRedaction.ts — keeps Secret values out of manifests the app stores
 * (the Deploy history in localStorage, shared by everyone who uses
 * the browser on Server).
 *
 * A stored manifest can be loaded back into the editor and deployed again, so
 * values are never replaced by a placeholder (it would be written into the
 * Secret) and keys are never dropped from a Secret (Server-Side Apply by the
 * same field manager would delete them). Instead every Secret document is
 * replaced as a whole by a comment line: a re-deploy from history leaves the
 * Secret alone. Secrets inside a `kind: List` are removed from its items, with
 * the same comment above the list.
 *
 * Documents without a Secret keep their text, comments included. A manifest
 * that does not parse is not stored at all (undefined): its Secrets cannot be
 * found. Reading goes through parseAllManifests so YAML 1.1 values keep their
 * meaning (lib/manifestYaml.ts).
 */
import type { Document } from 'yaml'
import { parseAllManifests, stringifyManifest } from './manifestYaml'

interface ObjectMeta {
  name?: unknown
  namespace?: unknown
}

interface ManifestObject {
  kind?: unknown
  metadata?: ObjectMeta
  items?: unknown
}

function isObject(value: unknown): value is ManifestObject {
  return typeof value === 'object' && value !== null && !Array.isArray(value)
}

function isSecret(value: unknown): value is ManifestObject {
  return isObject(value) && value.kind === 'Secret'
}

/** The comment that stands in for a Secret: names it, holds no value. */
export function secretPlaceholder(secret: ManifestObject): string {
  const name = typeof secret.metadata?.name === 'string' ? secret.metadata.name : '<unnamed>'
  const namespace = typeof secret.metadata?.namespace === 'string' ? secret.metadata.namespace : ''
  return `# Secret ${namespace ? `${namespace}/` : ''}${name}: values are not stored`
}

function redactDocument(doc: Document): { text: string; changed: boolean } {
  const value: unknown = doc.toJS()
  if (isSecret(value)) {
    return { text: `${secretPlaceholder(value)}\n`, changed: true }
  }
  if (isObject(value) && value.kind === 'List' && Array.isArray(value.items)) {
    const secrets = value.items.filter(isSecret)
    if (secrets.length > 0) {
      const kept = { ...value, items: value.items.filter(item => !isSecret(item)) }
      const comments = secrets.map(secretPlaceholder).join('\n')
      return { text: `${comments}\n${stringifyManifest(kept)}`, changed: true }
    }
  }
  // No directives: the join below writes the document separators.
  return { text: doc.toString({ directives: false }), changed: false }
}

/**
 * The manifest with every Secret replaced as described above; the original
 * text when it holds no Secret; undefined when it does not parse.
 */
export function redactSecretsInManifest(manifest: string): string | undefined {
  const docs = parseAllManifests(manifest)
  if (docs.some(doc => doc.errors.length > 0)) return undefined
  const redacted = docs.map(redactDocument)
  if (!redacted.some(doc => doc.changed)) return manifest
  return redacted.map(doc => doc.text).join('---\n')
}
