/**
 * cloudHandoff.test.ts — the result passed over the restart is read once,
 * and an old, future-dated or unreadable one is dropped.
 */
import { beforeEach, describe, expect, it } from 'vitest'
import { HANDOFF_MAX_AGE_MS, saveHandoff, takeHandoff } from '../cloudHandoff'

describe('cloudHandoff', () => {
  beforeEach(() => localStorage.clear())

  it('is read once', () => {
    saveHandoff({ file: '/home/u/.kube/x.yaml', contexts: ['gcp-demo-europe-west1-main'], at: 1000 })
    expect(takeHandoff(2000)).toEqual({ file: '/home/u/.kube/x.yaml', contexts: ['gcp-demo-europe-west1-main'], at: 1000 })
    expect(takeHandoff(2000)).toBeNull()
  })

  it('drops one too old or from the future, and removes it', () => {
    saveHandoff({ file: '/f', contexts: [], at: 1000 })
    expect(takeHandoff(1000 + HANDOFF_MAX_AGE_MS + 1)).toBeNull()
    expect(localStorage.length).toBe(0)
    saveHandoff({ file: '/f', contexts: [], at: 5000 })
    expect(takeHandoff(1000)).toBeNull()
  })

  it('drops one it cannot read', () => {
    localStorage.setItem('vorp:cloud-wizard-handoff', '{not json')
    expect(takeHandoff()).toBeNull()
    localStorage.setItem('vorp:cloud-wizard-handoff', JSON.stringify({ file: 1, contexts: [], at: Date.now() }))
    expect(takeHandoff()).toBeNull()
    expect(localStorage.length).toBe(0)
  })
})
