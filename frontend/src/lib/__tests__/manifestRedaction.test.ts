/**
 * manifestRedaction.test.ts — Secret documents never reach a stored manifest
 * a Secret is replaced as a whole by a comment, Secrets leave a
 * List's items, other documents keep their text, an unparsable manifest is not
 * stored, and a redacted manifest deployed again carries no Secret at all.
 */
import { describe, it, expect } from 'vitest'
import { redactSecretsInManifest, secretPlaceholder } from '../manifestRedaction'
import { parseAllManifests } from '../manifestYaml'
import { validateYamlSyntax } from '@/features/resources/utils/yamlValidation'

const secret = `apiVersion: v1
kind: Secret
metadata:
  name: db
  namespace: team-a
stringData:
  password: hunter2
`

const configMap = `# keep this comment
apiVersion: v1
kind: ConfigMap
metadata:
  name: app
data:
  enabled: "yes"
`

describe('redactSecretsInManifest', () => {
  it('returns a manifest without Secrets unchanged', () => {
    expect(redactSecretsInManifest(configMap)).toBe(configMap)
  })

  it('replaces a Secret document as a whole and keeps the other documents', () => {
    const out = redactSecretsInManifest(`${configMap}---\n${secret}`)!
    expect(out).not.toContain('hunter2')
    expect(out).not.toContain('stringData')
    expect(out).toContain('# Secret team-a/db: values are not stored')
    expect(out).toContain('# keep this comment')
    expect(out).toContain('enabled: "yes"')

    const kinds = parseAllManifests(out).map(doc => (doc.toJS() as { kind?: string } | null)?.kind)
    expect(kinds).toEqual(['ConfigMap', undefined]) // the Secret is only a comment now
  })

  it('writes one separator between documents', () => {
    const out = redactSecretsInManifest(`${secret}---\n${configMap}---\n${configMap}`)!
    expect(out).not.toMatch(/---\s*\n\s*---/)
  })

  it('leaves nothing to deploy for the Secret when Deploy reads the redacted text', () => {
    const out = redactSecretsInManifest(`${secret}---\n${configMap}`)!
    const { documents, errors } = validateYamlSyntax(out)
    expect(errors).toEqual([])
    expect(documents.map(doc => doc.identity?.kind).filter(Boolean)).toEqual(['ConfigMap'])
  })

  it('removes Secrets from a List and names them above it', () => {
    const list = `apiVersion: v1
kind: List
items:
  - apiVersion: v1
    kind: Secret
    metadata: { name: token }
    data: { key: c2VjcmV0 }
  - apiVersion: v1
    kind: ConfigMap
    metadata: { name: cfg }
`
    const out = redactSecretsInManifest(list)!
    expect(out).not.toContain('c2VjcmV0')
    expect(out).toContain('# Secret token: values are not stored')
    const value = parseAllManifests(out)[0].toJS() as { items: { kind: string }[] }
    expect(value.items.map(item => item.kind)).toEqual(['ConfigMap'])
  })

  it('does not store a manifest that does not parse', () => {
    expect(redactSecretsInManifest('kind: Secret\n  bad: [indent')).toBeUndefined()
  })

  it('names an unnamed Secret without a value', () => {
    expect(secretPlaceholder({ kind: 'Secret' })).toBe('# Secret <unnamed>: values are not stored')
  })
})
