// deployPreview.test.ts — the hub's previews as the lines of a confirmation,
// what is sent back as agreed to, and a hub that sends no preview.
import { describe, expect, test } from 'vitest'
import type { DeployPreview, ResourceApplyResult } from '@/services/adapters/types-actions'
import { NO_WARNINGS } from '../applyWarnings'
import {
  confirmedPreviews, deployPreviewView, olderHubNote, ownerName, removesFields, withChangedValues,
} from '../deployPreview'

const preview = (extra: Partial<DeployPreview> = {}): DeployPreview => ({
  digest: 'd', removedFields: [], removedOmitted: 0, changedLists: [], keptFields: [], overriddenFields: [], overriddenOmitted: 0, ...extra,
})
const doc = (name: string, p?: DeployPreview, extra: Partial<ResourceApplyResult> = {}): ResourceApplyResult => ({
  documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name, namespace: 'default', status: 'SUCCESS', action: 'UPDATED', preview: p, ...extra,
})

describe('deployPreviewView', () => {
  test('what goes, with replicas and shorter lists first and what was left out last', () => {
    const view = deployPreviewView([
      doc('web', preview({
        removedFields: ['spec.paused'], removedOmitted: 7,
        changedLists: [{ path: 'rules', from: 2, to: 1 }], replicas: { from: 3, to: 1 },
      })),
      doc('api', preview()),
    ])
    expect(view?.removed).toEqual([
      { resource: 'Deployment/web', lines: ['replicas: 3 → 1', 'rules: 2 → 1 items', 'spec.paused', 'and 7 more'] },
    ])
    expect(removesFields(view)).toBe(true)
  })

  test('what stays: a line per owner', () => {
    const view = deployPreviewView([doc('web', preview({
      keptFields: [
        { manager: 'sidecar-injector', count: 3, paths: ['a', 'b'] },
        { manager: 'vorpilot', count: 1, paths: ['c'] },
        { manager: '', count: 1, paths: ['d'] },
        { manager: 'kubectl-client-side-apply', count: 1, paths: ['spec.clusterIP'] },
      ],
    }))])
    expect(view?.kept).toEqual([
      { summary: 'Deployment/web: 3 fields not in the file stay, managed by sidecar-injector', lines: ['a', 'b', 'and 1 more'] },
      { summary: 'Deployment/web: 1 field not in the file stays, set by an action in VorPilot', lines: ['c'] },
      { summary: 'Deployment/web: 1 field not in the file stays, no owner recorded', lines: ['d'] },
      { summary: 'Deployment/web: 1 line removed from the file stays, the cluster keeps it', lines: ['spec.clusterIP'] },
    ])
    expect(removesFields(view)).toBe(false)
  })

  test('documents in several namespaces are told apart', () => {
    const changed = preview({ overriddenFields: ['spec.x'] })
    const view = deployPreviewView([doc('web', changed), doc('web', changed, { namespace: 'other' })])
    expect(view?.changed.map((g) => g.resource)).toEqual(['Deployment/web in default', 'Deployment/web in other'])
  })

  test('nothing to tell → undefined', () => {
    expect(deployPreviewView([doc('web', preview()), doc('api')])).toBeUndefined()
    expect(removesFields(undefined)).toBe(false)
  })
})

test('confirmedPreviews counts the documents sent, not the ones of the dry-run', () => {
  const results = [doc('dropped', preview({ digest: 'a' }), { documentIndex: 0 }), doc('failed'), doc('web', preview({ digest: 'c' }), { documentIndex: 2 })]
  expect(confirmedPreviews(results)).toEqual([{ documentIndex: 0, digest: 'a' }, { documentIndex: 2, digest: 'c' }])
  expect(confirmedPreviews(results.slice(1))).toEqual([{ documentIndex: 1, digest: 'c' }])
})

test('olderHubNote: only for a document that would be written and has no preview', () => {
  expect(olderHubNote([doc('web')])[0]).toContain('lines removed from the file stay in the cluster')
  expect(olderHubNote([doc('web', preview()), doc('api', undefined, { status: 'FAILED' })])).toEqual([])
  const conflicts = [{ fieldPath: '.a', manager: 'hpa' }]
  expect(olderHubNote([doc('web', undefined, { status: 'FAILED', conflicts })])).toHaveLength(1)
  expect(olderHubNote([doc('web', preview(), { status: 'FAILED', conflicts })])).toEqual([])
})

test('withChangedValues adds a row per value the cluster changed', () => {
  const results = [doc('web', preview({ overriddenFields: ['spec.x'] }))]
  expect(withChangedValues(NO_WARNINGS, results).rows).toEqual([expect.objectContaining({
    resource: 'Deployment/web', text: 'the cluster changed spec.x',
  })])
  expect(withChangedValues(NO_WARNINGS, [doc('web', preview())])).toBe(NO_WARNINGS)
  expect(withChangedValues(NO_WARNINGS, undefined)).toBe(NO_WARNINGS)
})

test('ownerName', () => {
  expect(['', 'vorpilot', 'scout', 'hpa'].map(ownerName)).toEqual([
    'another controller', 'an action in VorPilot', 'an action in VorPilot', 'hpa',
  ])
})
