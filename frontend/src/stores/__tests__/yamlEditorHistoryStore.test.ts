/**
 * yamlEditorHistoryStore.test.ts — the Deploy history stores no Secret values:
 * addEntry redacts the snapshot and the preview built from it, and
 * entries stored before are redacted once on load.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useYamlEditorHistoryStore } from '../yamlEditorHistoryStore'

const manifest = `apiVersion: v1
kind: Secret
metadata:
  name: db
stringData:
  password: hunter2
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: app
`

describe('yamlEditorHistoryStore Secret redaction', () => {
  beforeEach(() => {
    localStorage.clear()
    setActivePinia(createPinia())
  })

  it('stores neither the values nor a preview of them', () => {
    const store = useYamlEditorHistoryStore()
    store.addEntry({
      timestamp: 1, templateId: null, templateName: null, action: 'deploy', result: 'success',
      resourceList: [{ kind: 'Secret', name: 'db' }], manifest,
    })
    const entry = store.entries[0]
    expect(entry.manifest).toContain('# Secret db: values are not stored')
    expect(entry.manifest).toContain('kind: ConfigMap')
    expect(entry.manifestPreview).not.toContain('hunter2')
    expect(localStorage.getItem('vorp:yaml-history')).not.toContain('hunter2')
  })

  it('redacts entries stored before, once', () => {
    localStorage.setItem('vorp:yaml-history', JSON.stringify([{
      id: 'old', timestamp: 1, templateId: null, templateName: null, action: 'deploy', result: 'success',
      resourceList: [], manifest, manifestPreview: manifest,
    }]))
    const store = useYamlEditorHistoryStore()
    expect(store.entries[0].manifest).not.toContain('hunter2')
    expect(store.entries[0].manifestPreview).not.toContain('hunter2')
    expect(localStorage.getItem('vorp:yaml-history')).not.toContain('hunter2')
    expect(localStorage.getItem('vorp:yaml-history-redacted')).toBe('1')
  })

  it('drops the preview of an evicted manifest: it may hold data without its kind line', () => {
    const sortedSecret = 'apiVersion: v1\ndata:\n  password: aHVudGVyMg==\n'
    localStorage.setItem('vorp:yaml-history', JSON.stringify([{
      id: 'old', timestamp: 1, templateId: null, templateName: null, action: 'deploy', result: 'success',
      resourceList: [], manifestPreview: sortedSecret,
    }]))
    const store = useYamlEditorHistoryStore()
    expect(store.entries[0].manifestPreview).toBe('')
    expect(localStorage.getItem('vorp:yaml-history')).not.toContain('aHVudGVyMg==')
  })
})
