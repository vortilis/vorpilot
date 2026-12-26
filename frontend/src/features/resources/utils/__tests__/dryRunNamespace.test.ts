/**
 * Tests for dryRunNamespace utility.
 *
 * Covers:
 * - collectManifestNamespaces: gathers Namespace document names
 * - partitionDryRunFailures: suppresses self-provided-namespace "not found"
 *   false positives, keeps genuine failures and foreign-namespace not-found
 * - buildSuppressedInfoLine: null when empty, singular/plural namespace clause
 * - field-ownership conflicts: their own group, the confirm dialog's lines
 */
import { describe, test, expect } from 'vitest'
import {
  applyFailureText,
  collectManifestNamespaces,
  collectManifestServiceAccounts,
  collectManifestKinds,
  partitionDryRunFailures,
  buildSuppressedInfoLine,
  buildSuppressedInfoLines,
  buildConflictLines,
  buildConfirmNotes,
} from '../dryRunNamespace'
import type { ParsedDocument } from '../yamlValidation'
import type {
  ApplyManifestResponse,
  ResourceApplyResult,
} from '@/services/adapters/types-actions'

function doc(kind: string, name: string, namespace = ''): ParsedDocument {
  return {
    index: 0,
    startLine: 1,
    endLine: 1,
    content: '',
    identity: { apiVersion: 'v1', kind, name, namespace },
  }
}

function failed(
  kind: string,
  name: string,
  namespace: string,
  errorMessage: string
): ResourceApplyResult {
  return { documentIndex: 0, apiVersion: 'v1', kind, name, namespace, status: 'FAILED', errorMessage }
}

function response(results: ResourceApplyResult[], success = false): ApplyManifestResponse {
  return { success, status: 'partial_success', message: '', results }
}

describe('collectManifestNamespaces', () => {
  test('collects names of Namespace documents', () => {
    const docs = [
      doc('Namespace', 'vorp-debug'),
      doc('Pod', 'p', 'vorp-debug'),
      doc('Namespace', 'other'),
    ]
    expect([...collectManifestNamespaces(docs)].sort()).toEqual(['other', 'vorp-debug'])
  })

  test('empty when no Namespace documents', () => {
    expect(collectManifestNamespaces([doc('Pod', 'p', 'x')]).size).toBe(0)
  })

  test('ignores documents without identity', () => {
    const noId: ParsedDocument = { index: 0, startLine: 1, endLine: 1, content: '', identity: null }
    expect(collectManifestNamespaces([noId]).size).toBe(0)
  })
})

describe('partitionDryRunFailures', () => {
  const provided = new Set(['vorp-debug'])

  test('suppresses namespace-not-found for a namespace the manifest creates', () => {
    const res = response([
      failed('Pod', 'debug-pod', 'vorp-debug', 'namespaces "vorp-debug" not found'),
      failed('ServiceAccount', 'sa', 'vorp-debug', 'namespaces "vorp-debug" not found'),
    ])
    const { realFailures, suppressed } = partitionDryRunFailures(res, provided)
    expect(realFailures).toHaveLength(0)
    expect(suppressed).toHaveLength(2)
  })

  test('keeps namespace-not-found for a namespace NOT in the manifest', () => {
    const res = response([failed('Pod', 'p', 'prod', 'namespaces "prod" not found')])
    const { realFailures, suppressed } = partitionDryRunFailures(res, provided)
    expect(realFailures).toHaveLength(1)
    expect(suppressed).toHaveLength(0)
  })

  test('keeps genuine non-namespace failures even in a provided namespace', () => {
    const res = response([
      failed('Pod', 'p', 'vorp-debug', 'admission webhook "x" denied the request'),
    ])
    const { realFailures, suppressed } = partitionDryRunFailures(res, provided)
    expect(realFailures).toHaveLength(1)
    expect(suppressed).toHaveLength(0)
  })

  test('ignores non-FAILED results', () => {
    const ok: ResourceApplyResult = {
      documentIndex: 0,
      apiVersion: 'v1',
      kind: 'Namespace',
      name: 'vorp-debug',
      namespace: '',
      status: 'SUCCESS',
      action: 'CREATED',
    }
    const res = response([ok, failed('Pod', 'p', 'vorp-debug', 'namespaces "vorp-debug" not found')])
    const { realFailures, suppressed } = partitionDryRunFailures(res, provided)
    expect(realFailures).toHaveLength(0)
    expect(suppressed).toHaveLength(1)
  })

  test('empty results → empty partitions', () => {
    const { realFailures, suppressed } = partitionDryRunFailures(response([]), provided)
    expect(realFailures).toHaveLength(0)
    expect(suppressed).toHaveLength(0)
  })
})

describe('buildSuppressedInfoLine', () => {
  test('null when nothing suppressed', () => {
    expect(buildSuppressedInfoLine([])).toBeNull()
  })

  test('single resource, single namespace clause', () => {
    const line = buildSuppressedInfoLine([failed('Pod', 'debug-pod', 'vorp-debug', 'x')])
    expect(line).toContain('Pod/debug-pod')
    expect(line).toContain('namespace "vorp-debug"')
  })

  test('multiple resources, single namespace', () => {
    const line = buildSuppressedInfoLine([
      failed('Pod', 'p', 'vorp-debug', 'x'),
      failed('ServiceAccount', 'sa', 'vorp-debug', 'x'),
    ])!
    expect(line).toContain('Pod/p, ServiceAccount/sa')
    expect(line).toContain('namespace "vorp-debug"')
  })

  test('multiple namespaces pluralize the clause', () => {
    const line = buildSuppressedInfoLine([
      failed('Pod', 'p', 'ns-a', 'x'),
      failed('Pod', 'q', 'ns-b', 'x'),
    ])!
    expect(line).toContain('namespaces "ns-a", "ns-b"')
  })
})

// The Shell set's Pod names a ServiceAccount the same manifest creates.
// The message as the API server returned it on a dry-run (from the field).
const SA_LOOKUP = 'failed to apply resource: pods "vorp-shell-607bfe01" is forbidden: error looking up service '
  + 'account default/vorp-shell-607bfe01: serviceaccount "vorp-shell-607bfe01" not found'

describe('collectManifestServiceAccounts', () => {
  test('collects namespace/name of ServiceAccount documents that have a namespace', () => {
    const docs = [doc('ServiceAccount', 'vorp-shell-1', 'team-a'), doc('ServiceAccount', 'no-ns'), doc('Pod', 'p', 'team-a')]
    expect([...collectManifestServiceAccounts(docs)]).toEqual(['team-a/vorp-shell-1'])
  })
})

describe('partitionDryRunFailures — ServiceAccount the manifest creates', () => {
  const pod = () => ({ ...failed('Pod', 'vorp-shell-607bfe01', 'default', SA_LOOKUP), reason: 'Forbidden' })

  test('suppresses the service-account lookup failure when the manifest provides it', () => {
    const p = partitionDryRunFailures(response([pod()]), new Set(), new Set(['default/vorp-shell-607bfe01']))
    expect(p.realFailures).toHaveLength(0)
    expect(p.suppressedServiceAccount.map((r) => r.name)).toEqual(['vorp-shell-607bfe01'])
    expect(p.suppressed).toHaveLength(0)
  })

  test('keeps it when the ServiceAccount is not in the manifest, or in another namespace', () => {
    expect(partitionDryRunFailures(response([pod()]), new Set()).realFailures).toHaveLength(1)
    expect(partitionDryRunFailures(response([pod()]), new Set(), new Set(['team-a/vorp-shell-607bfe01'])).realFailures).toHaveLength(1)
  })

  test('a genuine refusal of the same Pod stays a failure', () => {
    const rbac = failed('Pod', 'vorp-shell-607bfe01', 'default', 'pods "vorp-shell-607bfe01" is forbidden: User "u" cannot patch resource "pods"')
    const p = partitionDryRunFailures(response([rbac]), new Set(), new Set(['default/vorp-shell-607bfe01']))
    expect(p.realFailures).toEqual([rbac])
  })

  test('the info lines name both deferrals', () => {
    const p = partitionDryRunFailures(
      response([pod(), failed('ServiceAccount', 'sa', 'vorp-debug', 'namespaces "vorp-debug" not found')]),
      new Set(['vorp-debug']),
      new Set(['default/vorp-shell-607bfe01']),
    )
    expect(buildSuppressedInfoLines(p)).toEqual([
      'ℹ ServiceAccount/sa — validated after namespace "vorp-debug" is created',
      'ℹ Pod/vorp-shell-607bfe01 — validated after its ServiceAccount is created',
    ])
    expect(buildSuppressedInfoLines(partitionDryRunFailures(response([]), new Set()))).toEqual([])
  })
})

// An object of a CRD this manifest defines is unknown to the dry-run.
const CRD_DOC: ParsedDocument = {
  index: 0, startLine: 1, endLine: 8,
  content: 'apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: cats.zoo.example.com\nspec:\n  group: zoo.example.com\n  names: { kind: Cat, plural: cats }\n',
  identity: { apiVersion: 'apiextensions.k8s.io/v1', kind: 'CustomResourceDefinition', name: 'cats.zoo.example.com', namespace: '' },
}

function failedObject(apiVersion: string, kind: string, errorMessage: string): ResourceApplyResult {
  return { ...failed(kind, 'felix', 'ns', errorMessage), apiVersion }
}

describe('collectManifestKinds', () => {
  test('collects group/Kind of the CRDs only', () => {
    expect([...collectManifestKinds([CRD_DOC, doc('Namespace', 'ns')])]).toEqual(['zoo.example.com/Cat'])
  })

  test('ignores a CRD whose content does not parse or lacks names', () => {
    expect(collectManifestKinds([{ ...CRD_DOC, content: 'spec: [' }]).size).toBe(0)
    expect(collectManifestKinds([{ ...CRD_DOC, content: 'spec:\n  group: g\n' }]).size).toBe(0)
  })
})

describe('partitionDryRunFailures — CRD the manifest defines', () => {
  const kinds = new Set(['zoo.example.com/Cat'])
  const NOT_FOUND = 'resource type not found in cluster discovery: kind "zoo.example.com/Cat" in cluster c'

  test('suppresses a type-not-found refusal of its objects', () => {
    const partition = partitionDryRunFailures(response([
      failedObject('zoo.example.com/v1', 'Cat', NOT_FOUND),
      failedObject('zoo.example.com/v1', 'Cat', 'failed to apply resource: the server could not find the requested resource'),
    ]), new Set(), new Set(), kinds)
    expect(partition.realFailures).toEqual([])
    expect(partition.suppressedKind).toHaveLength(2)
    expect(buildSuppressedInfoLines(partition)).toEqual([
      'ℹ Cat/felix, Cat/felix — validated after its CustomResourceDefinition is created',
    ])
  })

  test('keeps other errors, other groups and kinds the manifest does not define', () => {
    const partition = partitionDryRunFailures(response([
      failedObject('zoo.example.com/v1', 'Cat', 'admission webhook denied the request'),
      failedObject('other.example.com/v1', 'Cat', NOT_FOUND),
      failedObject('zoo.example.com/v1', 'Dog', NOT_FOUND),
    ]), new Set(), new Set(), kinds)
    expect(partition.realFailures).toHaveLength(3)
    expect(partition.suppressedKind).toEqual([])
  })
})

describe('partitionDryRunFailures — field-ownership conflicts', () => {
  const conflicted: ResourceApplyResult = {
    ...failed('Deployment', 'web', 'default', 'Apply failed with 2 conflicts'),
    reason: 'Conflict',
    conflicts: [
      { fieldPath: '.spec.replicas', manager: 'kube-controller-manager' },
      { fieldPath: '.metadata.labels.app', manager: '' },
    ],
  }

  test('a document with conflicts leaves the failures for the confirm dialog', () => {
    const partition = partitionDryRunFailures(response([
      conflicted,
      failed('Pod', 'p', 'default', 'admission webhook denied the request'),
    ]), new Set())
    expect(partition.conflicts).toEqual([conflicted])
    expect(partition.realFailures.map((r) => r.name)).toEqual(['p'])
  })

  test('a Conflict without field detail stays a failure', () => {
    const bare = { ...failed('ConfigMap', 'c', 'default', 'Apply failed with 1 conflict'), reason: 'Conflict' }
    expect(partitionDryRunFailures(response([bare]), new Set()).realFailures).toEqual([bare])
  })

  test('one line per resource and manager, then what Force apply does', () => {
    const two = {
      ...conflicted,
      name: 'api',
      conflicts: [
        { fieldPath: '.data.a', manager: 'kubectl-create' },
        { fieldPath: '.data.b', manager: 'kubectl-create' },
      ],
    }
    expect(buildConflictLines([conflicted, two])).toEqual([
      '⚠ Deployment/web: .spec.replicas is managed by kube-controller-manager',
      '⚠ Deployment/web: .metadata.labels.app is managed by another controller',
      '⚠ Deployment/api: .data.a, .data.b are managed by kubectl-create',
      'Check "Force apply" to take these fields over. Without it, these resources fail.',
    ])
    expect(buildConflictLines([])).toEqual([])
  })

  test('a field an action of ours changed is said to be so, by its new and its old name', () => {
    const by = (manager: string, ...paths: string[]) => ({
      ...conflicted, conflicts: paths.map((fieldPath) => ({ fieldPath, manager })),
    })
    expect(buildConflictLines([by('vorpilot', '.spec.replicas'), by('scout', '.a', '.b')]).slice(0, 2)).toEqual([
      '⚠ Deployment/web: .spec.replicas was changed by an action in VorPilot',
      '⚠ Deployment/web: .a, .b were changed by an action in VorPilot',
    ])
  })

  test('a refused write names the conflict in the same words, any other failure as the hub does', () => {
    const conflict = { ...conflicted, conflicts: [
      { fieldPath: '.spec.replicas', manager: 'vorpilot' }, { fieldPath: '.data.a', manager: 'argocd' },
    ] }
    expect(applyFailureText(conflict)).toBe('Not written: .spec.replicas was changed by an action in VorPilot; '
      + '.data.a is managed by argocd. Deploy with "Force apply" to take over.')
    expect(applyFailureText(failed('Pod', 'a', 'b', 'denied'))).toBe('denied')
    expect(applyFailureText(failed('Pod', 'a', 'b', ''))).toBe('Failed to apply')
  })

  test('the confirm notes put deferred validation before conflicts', () => {
    const partition = partitionDryRunFailures(response([
      conflicted,
      failed('Pod', 'debug-pod', 'vorp-debug', 'namespaces "vorp-debug" not found'),
    ]), new Set(['vorp-debug']))
    const notes = buildConfirmNotes(partition)
    expect(notes[0]).toMatch(/^ℹ Pod\/debug-pod/)
    expect(notes.slice(1)).toEqual(buildConflictLines([conflicted]))
  })
})
