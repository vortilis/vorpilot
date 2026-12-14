/**
 * yamlListExpand.test.ts — Lists and JSON arrays become one document per item;
 * everything else comes back as written.
 */
import { describe, test, expect } from 'vitest'
import { expandManifestLists } from '../yamlListExpand'
import { validateYamlSyntax } from '../yamlValidation'

const CM_A = 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n'
const CM_B = 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: b\n'

/** "Kind/name" of every document with an identity. */
function names(manifest: string): string[] {
  return validateYamlSyntax(manifest).documents
    .filter((d) => d.identity)
    .map((d) => `${d.identity!.kind}/${d.identity!.name}`)
}

describe('expandManifestLists', () => {
  test('a manifest without lists comes back byte for byte', () => {
    const manifest = `# keep me\n${CM_A}---  \n${CM_B}`
    expect(expandManifestLists(manifest)).toBe(manifest)
  })

  test('kind List becomes its items', () => {
    const list = 'apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n- apiVersion: v1\n  kind: Secret\n  metadata: {name: b}\n'
    expect(names(expandManifestLists(list))).toEqual(['ConfigMap/a', 'Secret/b'])
  })

  test('a JSON array becomes its items', () => {
    const array = '[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}},{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"b"}}]'
    expect(names(expandManifestLists(array))).toEqual(['ConfigMap/a', 'ConfigMap/b'])
  })

  test('a typed list with items and a list inside a list are expanded', () => {
    const typed = '{"apiVersion":"v1","kind":"ConfigMapList","items":[{"apiVersion":"v1","kind":"List","items":[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"inner"}}]}]}'
    expect(names(expandManifestLists(typed))).toEqual(['ConfigMap/inner'])
  })

  test('other documents keep their text and order around an expanded one', () => {
    const list = 'apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Secret\n  metadata: {name: s}\n'
    const out = expandManifestLists(`${CM_A}---\n${list}---\n${CM_B}`)
    expect(names(out)).toEqual(['ConfigMap/a', 'Secret/s', 'ConfigMap/b'])
    expect(out.startsWith(CM_A)).toBe(true)
  })

  test('a kind ending in List without items is an object', () => {
    const allow = 'apiVersion: example.com/v1\nkind: AllowList\nmetadata:\n  name: x\n'
    expect(expandManifestLists(allow)).toBe(allow)
  })

  test('kind List without items is empty', () => {
    expect(names(expandManifestLists(`${CM_A}---\napiVersion: v1\nkind: List\n`))).toEqual(['ConfigMap/a'])
  })

  test('a list with an item that is not an object stays as written', () => {
    const bad = '[{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"a"}}, 7]'
    expect(expandManifestLists(bad)).toBe(bad)
  })

  test('values keep their YAML 1.1 meaning when written anew', () => {
    const list = "apiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: ConfigMap\n  metadata: {name: a}\n  data: {flag: 'yes'}\n"
    expect(expandManifestLists(list)).toMatch(/flag: "yes"|flag: 'yes'/)
  })
})
