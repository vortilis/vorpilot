/**
 * kubeconfigEdit.test.ts — the kubeconfig page's edit rules: why a file is
 * not editable, which clusters and users a context may use, the overridden
 * definition that takes effect, the warnings of each kind of edit, a refusal's
 * code, and the hash snapshot.
 */
import { describe, expect, it } from 'vitest'
import type { backend } from '../../../../wailsjs/go/models'
import {
  deleteWarnings, editWarnings, entryRefsOf, fileEditBlock, fileHashes, firstExistingFile, hashesChanged, parseEditError,
  sameFileNames, twinFile,
} from '../kubeconfigEdit'
import { FIRST, SECOND, kubeconfigFixture } from './kubeconfigFixture'

const none = { pinnedViews: 0, open: false, panelTabs: 0, portForwards: 0 }

function withFile(patch: Partial<backend.KubeconfigViewFile>): backend.KubeconfigView {
  const view = kubeconfigFixture()
  view.files[0] = { ...view.files[0], ...patch } as backend.KubeconfigViewFile
  return view
}

describe('fileEditBlock', () => {
  it('allows a loaded, writable, plain file', () => {
    expect(fileEditBlock(kubeconfigFixture(), FIRST)).toBe('')
  })

  it('says why a file is not edited', () => {
    expect(fileEditBlock(withFile({ writable: false }), FIRST)).toContain('cannot be written')
    expect(fileEditBlock(withFile({ unsupported: 'holds more than one YAML document' }), FIRST)).toContain('more than one YAML document')
    expect(fileEditBlock(withFile({ error: 'x' }), FIRST)).toContain('does not load')
    expect(fileEditBlock(withFile({ exists: false }), FIRST)).toContain('no longer there')
    const twice = kubeconfigFixture()
    twice.files[1] = { ...twice.files[1], duplicateOf: FIRST } as backend.KubeconfigViewFile
    expect(fileEditBlock(twice, FIRST)).toContain('listed twice')
    expect(fileEditBlock(twice, SECOND)).toContain('listed twice')
  })
})

describe('the same-file rule and twins', () => {
  it('offers the clusters and users in effect of the context\'s own file', () => {
    const view = kubeconfigFixture()
    expect(sameFileNames(view, 'cluster', FIRST)).toEqual(['prod', 'stage-old'])
    expect(sameFileNames(view, 'cluster', SECOND)).toEqual(['stage'])
    expect(sameFileNames(view, 'user', SECOND)).toEqual([])
  })

  it('finds the overridden definition that takes effect', () => {
    const view = kubeconfigFixture()
    expect(twinFile(view, view.contexts, 'twice', FIRST)).toBe(SECOND)
    expect(twinFile(view, view.clusters, 'prod', FIRST)).toBe(SECOND)
    expect(twinFile(view, view.contexts, 'prod', FIRST)).toBe('')
  })

  it('writes current-context to the first existing file', () => {
    expect(firstExistingFile(withFile({ exists: false }))?.path).toBe(SECOND)
  })
})

describe('editWarnings', () => {
  const busy = { pinnedViews: 2, open: true, panelTabs: 1, portForwards: 3 }

  it('names pinned views, the open cluster and the sessions Scout closes', () => {
    const warnings = editWarnings('rename', 'prod', busy, 'stage.yaml')
    expect(warnings).toEqual([
      '2 pinned views of prod will no longer show.',
      'prod is open: the app leaves it.',
      'Scout closes 1 terminal or log tab and 3 port-forwards of prod.',
      'The definition of prod in stage.yaml takes effect instead.',
    ])
  })

  it('warns a namespace or re-point of reloading, not of pins', () => {
    const warnings = editWarnings('namespace', 'prod', busy)
    expect(warnings[0]).toBe('prod is open: its views reload.')
    expect(warnings.some(w => w.includes('pinned'))).toBe(false)
  })

  it('warns nothing of a cluster with nothing open', () => {
    expect(editWarnings('repoint', 'x', none)).toEqual([])
  })
})

describe('a selection to delete', () => {
  it('names the definitions of the selected rows, skipping placeholders and headers', () => {
    expect(entryRefsOf(kubeconfigFixture(), ['context:1:prod', 'missing:user:ghost', 'group:other', 'user:1:oidc', 'cluster:2:prod'])).toEqual([
      { kind: 'context', name: 'prod', file: FIRST },
      { kind: 'user', name: 'oidc', file: FIRST },
      { kind: 'cluster', name: 'prod', file: SECOND },
    ])
  })

  it('sums what the deleted contexts have open and names the current one', () => {
    const impacts: Record<string, typeof none> = {
      a: { pinnedViews: 1, open: false, panelTabs: 1, portForwards: 0 },
      b: { pinnedViews: 2, open: true, panelTabs: 0, portForwards: 2 },
    }
    expect(deleteWarnings(['a', 'b'], name => impacts[name], 'b')).toEqual([
      '3 pinned views of these 2 contexts will no longer show.',
      'b is open: the app leaves it.',
      'Scout closes 1 terminal or log tab and 2 port-forwards of these 2 contexts.',
      "b is kubectl's current context; it is left pointing at the deleted context, as kubectl leaves it.",
    ])
    expect(deleteWarnings([], () => none, 'x')).toEqual([])
  })

  it('keeps in the app a context whose overridden definition takes effect', () => {
    const impacts: Record<string, typeof none> = {
      a: { pinnedViews: 1, open: false, panelTabs: 0, portForwards: 0 },
      twice: { pinnedViews: 4, open: true, panelTabs: 1, portForwards: 0 },
    }
    expect(deleteWarnings(['a', 'twice'], name => impacts[name], 'twice', new Map([['twice', 'stage.yaml']]))).toEqual([
      '1 pinned view of these 2 contexts will no longer show.',
      'twice is open: its views reload.',
      'Scout closes 1 terminal or log tab of these 2 contexts.',
      "twice is kubectl's current context; its definition in stage.yaml takes effect.",
    ])
  })
})

describe('refusals and hashes', () => {
  it('reads the code of a refusal', () => {
    expect(parseEditError('file-changed: config changed.')).toEqual({ code: 'file-changed', message: 'config changed.' })
    expect(parseEditError(new Error('name-taken: taken'))).toEqual({ code: 'name-taken', message: 'taken' })
    expect(parseEditError('boom')).toEqual({ code: '', message: 'boom' })
  })

  it('tells a changed file from a snapshot', () => {
    const view = kubeconfigFixture()
    const snapshot = fileHashes(view)
    expect(hashesChanged(view, snapshot)).toBe(false)
    expect(hashesChanged(withFile({ hash: 'other' }), snapshot)).toBe(true)
  })
})
