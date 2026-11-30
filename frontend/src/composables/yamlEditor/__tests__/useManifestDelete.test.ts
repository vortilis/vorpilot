/**
 * useManifestDelete.test.ts — smoke tests for the shared delete core.
 *
 * Guards the extraction of the delete flow out of useYamlDelete (which had no
 * tests). Covers the three terminal paths: happy delete → onComplete; nothing
 * to delete (all missing); cancel at confirm. Uses the REAL extractResourceRefs
 * / checkResourcesExist (parse + existence) with mocked cluster/dialog/bulk deps.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref } from 'vue'

const getResource = vi.fn()
const confirm = vi.fn()
const executeDelete = vi.fn()
const startBulkProgress = vi.fn()
const updateBulkNodeStatus = vi.fn()
const successSpy = vi.fn()
const warningSpy = vi.fn()
const errorSpy = vi.fn()

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ getResource }),
}))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ success: successSpy, error: errorSpy, warning: warningSpy }),
}))
vi.mock('@/stores/actionDialogsStore', () => ({
  useActionDialogsStore: () => ({ confirm, startBulkProgress, updateBulkNodeStatus }),
}))
vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => ({ isNamespaced: (rt: string) => !['namespaces', 'clusterrolebindings'].includes(rt) }),
}))
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ namespace: '' }),
}))
vi.mock('@/composables/useBulkAction', () => ({
  useBulkAction: () => ({ executeDelete }),
}))

import { useManifestDelete } from '../useManifestDelete'

const POD = [
  'apiVersion: v1',
  'kind: Pod',
  'metadata:',
  '  name: p',
  '  namespace: default',
  'spec:',
  '  containers:',
  '    - name: c',
  '      image: busybox',
].join('\n')

describe('useManifestDelete — deleteManifestResources', () => {
  beforeEach(() => {
    getResource.mockReset()
    confirm.mockReset()
    executeDelete.mockReset()
    startBulkProgress.mockReset()
    updateBulkNodeStatus.mockReset()
    successSpy.mockReset()
    warningSpy.mockReset()
    errorSpy.mockReset()
  })

  test('happy path: existing resource → confirm → bulk delete → onComplete', async () => {
    getResource.mockResolvedValue({}) // resource exists
    confirm.mockResolvedValue('confirm')
    executeDelete.mockResolvedValue({ failed: 0, successful: 1, totalTargets: 1 })
    const onComplete = vi.fn()
    const saving = ref(false)

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(POD, 'c1', saving, onComplete)

    expect(executeDelete).toHaveBeenCalledTimes(1) // no bindings → one pass
    expect(onComplete).toHaveBeenCalledTimes(1)
    expect(onComplete.mock.calls[0][0]).toMatchObject({ failed: 0, successful: 1, totalTargets: 1 })
    expect(successSpy).toHaveBeenCalled()
    expect(saving.value).toBe(false) // reset in finally
  })

  test('nothing to delete: resource missing → warning, no confirm/delete/onComplete', async () => {
    getResource.mockRejectedValue(new Error('pods "p" not found'))
    const onComplete = vi.fn()
    const saving = ref(false)

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(POD, 'c1', saving, onComplete)

    expect(confirm).not.toHaveBeenCalled()
    expect(executeDelete).not.toHaveBeenCalled()
    expect(onComplete).not.toHaveBeenCalled()
    expect(warningSpy).toHaveBeenCalledWith('Nothing to delete', expect.any(String))
    expect(saving.value).toBe(false)
  })

  test('cancel at confirm: no bulk delete, no onComplete', async () => {
    getResource.mockResolvedValue({})
    confirm.mockResolvedValue('cancel')
    const onComplete = vi.fn()
    const saving = ref(false)

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(POD, 'c1', saving, onComplete)

    expect(executeDelete).not.toHaveBeenCalled()
    expect(onComplete).not.toHaveBeenCalled()
  })
})

// The Node debug set: the binding names the ServiceAccount, which lives in
// the Namespace of the same set.
const NODE_SET = `apiVersion: v1
kind: Namespace
metadata:
  name: vorp-debug
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-debug
  namespace: vorp-debug
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: vorp-debug-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
  - kind: ServiceAccount
    name: vorp-debug
    namespace: vorp-debug
---
apiVersion: v1
kind: Pod
metadata:
  name: debug-pod
  namespace: vorp-debug
`

const names = (refs: Array<{ resourceType: string; name: string }>) => refs.map((r) => `${r.resourceType}/${r.name}`)
const okSummary = (n: number) => ({ failed: 0, successful: n, totalTargets: n, failedTargets: [] })
type Ref = { name: string; namespace?: string; resourceType: string }
type OnUpdate = (u: object) => void
/** executeDelete that reports success for every resource, tagged with its type as useBulkAction does. */
const deleteAllOk = async (refs: Ref[], _o: unknown, onUpdate?: OnUpdate) => {
  for (const r of refs) {
    onUpdate?.({ resourceName: r.name, resourceNamespace: r.namespace ?? '', resourceType: r.resourceType, success: true, message: '' })
  }
  return okSummary(refs.length)
}

const SHELL_SET = `apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-shell-abc
  namespace: team-a
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: vorp-shell-abc
  namespace: team-a
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: edit }
subjects:
  - kind: ServiceAccount
    name: vorp-shell-abc
    namespace: team-a
---
apiVersion: v1
kind: Pod
metadata:
  name: vorp-shell-abc
  namespace: team-a
`

describe('useManifestDelete — several manifests', () => {
  beforeEach(() => {
    getResource.mockReset()
    confirm.mockReset()
    executeDelete.mockReset()
    updateBulkNodeStatus.mockReset()
    warningSpy.mockReset()
    errorSpy.mockReset()
  })

  test('omitAbsentManifests leaves a manifest none of whose resources exists out of the dialog', async () => {
    // The Node set exists; the Pod manifest does not.
    getResource.mockImplementation(async (p: { name: string }) => {
      if (p.name === 'p') throw new Error('pods "p" not found')
      return {}
    })
    confirm.mockResolvedValue('cancel')

    const { deleteManifestResources } = useManifestDelete()
    const outcome = await deleteManifestResources([NODE_SET, POD], 'c1', ref(false), undefined, { omitAbsentManifests: true })

    const shown: string[] = confirm.mock.calls[0][0].resourceNames
    expect(shown.some((s) => s.includes('pods/default/p'))).toBe(false)
    expect(shown.filter((s) => s.startsWith('✓'))).toHaveLength(4)
    expect(outcome).toEqual({ checked: true, nothingFound: false })
  })

  test('a failed existence check does not count as existing', async () => {
    getResource.mockImplementation(async (p: { name: string }) => {
      if (p.name === 'p') return {}
      throw new Error('forbidden: cannot get') // no cluster permissions for the Node set
    })
    confirm.mockResolvedValue('cancel')

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources([NODE_SET, POD], 'c1', ref(false), undefined, { omitAbsentManifests: true })

    const shown: string[] = confirm.mock.calls[0][0].resourceNames
    expect(shown).toEqual(['✓ pods/default/p'])
  })

  test('quietWhenNothing: no warning, the caller learns nothingFound', async () => {
    getResource.mockRejectedValue(new Error('not found'))

    const { deleteManifestResources } = useManifestDelete()
    const outcome = await deleteManifestResources([NODE_SET], 'c1', ref(false), undefined, { quietWhenNothing: true })

    expect(warningSpy).not.toHaveBeenCalled()
    expect(outcome).toEqual({ checked: true, nothingFound: true })
  })

  test('no valid resources: not checked', async () => {
    const { deleteManifestResources } = useManifestDelete()
    const outcome = await deleteManifestResources('foo: bar\n', 'c1', ref(false))
    expect(outcome).toEqual({ checked: false, nothingFound: false })
    expect(getResource).not.toHaveBeenCalled()
  })
})

describe('useManifestDelete — bindings first', () => {
  beforeEach(() => {
    getResource.mockReset().mockResolvedValue({})
    confirm.mockReset().mockResolvedValue('confirm')
    executeDelete.mockReset()
    updateBulkNodeStatus.mockReset()
    successSpy.mockReset()
    warningSpy.mockReset()
    errorSpy.mockReset()
  })

  test('deletes the bindings in a first pass, the rest in a second', async () => {
    executeDelete.mockImplementation(deleteAllOk)
    const onComplete = vi.fn()

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false), onComplete)

    expect(executeDelete).toHaveBeenCalledTimes(2)
    expect(names(executeDelete.mock.calls[0][0])).toEqual(['clusterrolebindings/vorp-debug-admin'])
    expect(names(executeDelete.mock.calls[1][0]).sort()).toEqual(
      ['namespaces/vorp-debug', 'pods/debug-pod', 'serviceaccounts/vorp-debug'],
    )
    expect(onComplete.mock.calls[0][0]).toMatchObject({ totalTargets: 4, successful: 4, failed: 0 })
    expect(successSpy).toHaveBeenCalled()
  })

  test('a manifest of bindings only takes one pass', async () => {
    const onlyBinding = NODE_SET.split('---\n')[2]
    executeDelete.mockImplementation(deleteAllOk)

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(onlyBinding, 'c1', ref(false))

    expect(executeDelete).toHaveBeenCalledTimes(1)
  })

  test('a binding that survives keeps its ServiceAccount and Namespace', async () => {
    executeDelete.mockImplementation(async (refs: Array<{ name: string; resourceType: string }>, _o: unknown, onUpdate: (u: object) => void) => {
      if (refs[0].resourceType === 'clusterrolebindings') {
        onUpdate({ resourceName: 'vorp-debug-admin', resourceNamespace: '', success: false, message: 'forbidden' })
        return { failed: 1, successful: 0, totalTargets: 1, failedTargets: ['vorp-debug-admin'] }
      }
      return okSummary(refs.length)
    })
    const onComplete = vi.fn()

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false), onComplete)

    expect(executeDelete).toHaveBeenCalledTimes(2)
    expect(names(executeDelete.mock.calls[1][0])).toEqual(['pods/debug-pod'])
    const kept = updateBulkNodeStatus.mock.calls.filter((c) => String(c[3]).startsWith('kept:'))
    expect(kept.map((c) => c[1]).sort()).toEqual(['namespaces/vorp-debug', 'serviceaccounts/vorp-debug/vorp-debug'])
    expect(onComplete.mock.calls[0][0]).toMatchObject({ totalTargets: 4, successful: 1, failed: 3 })
    expect(warningSpy).toHaveBeenCalledWith('Deleted 1/4', expect.stringContaining('3'))
  })

  test('a binding already gone counts as deleted', async () => {
    executeDelete.mockImplementation(async (refs: Array<{ resourceType: string }>, _o: unknown, onUpdate: (u: object) => void) => {
      if (refs[0].resourceType === 'clusterrolebindings') {
        onUpdate({ resourceName: 'vorp-debug-admin', resourceNamespace: '', success: false, message: 'clusterrolebindings "vorp-debug-admin" not found' })
        return { failed: 1, successful: 0, totalTargets: 1, failedTargets: [] }
      }
      return okSummary(refs.length)
    })

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false))

    expect(names(executeDelete.mock.calls[1][0]).sort()).toEqual(
      ['namespaces/vorp-debug', 'pods/debug-pod', 'serviceaccounts/vorp-debug'],
    )
  })

  test('a namespaced RoleBinding that fails keeps its ServiceAccount (gRPC-Web updates carry the namespace)', async () => {
    executeDelete.mockImplementation(async (refs: Ref[], _o: unknown, onUpdate: OnUpdate) => {
      if (refs[0].resourceType === 'rolebindings') {
        onUpdate({ resourceName: 'vorp-shell-abc', resourceNamespace: 'team-a', success: false, message: 'forbidden' })
        return { failed: 1, successful: 0, totalTargets: 1, failedTargets: [] }
      }
      return deleteAllOk(refs, _o, onUpdate)
    })

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(SHELL_SET, 'c1', ref(false))

    expect(names(executeDelete.mock.calls[1][0])).toEqual(['pods/vorp-shell-abc'])
  })

  test('a binding with no status of its own (a broken stream) counts as alive', async () => {
    executeDelete.mockImplementation(async (refs: Ref[], _o: unknown, onUpdate: OnUpdate) => {
      if (refs[0].resourceType === 'clusterrolebindings') {
        onUpdate({ resourceName: '', resourceNamespace: '', success: true, message: 'Completed', completed: true })
        return okSummary(1)
      }
      return deleteAllOk(refs, _o, onUpdate)
    })

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false))

    expect(names(executeDelete.mock.calls[1][0])).toEqual(['pods/debug-pod'])
  })

  test('a binding that could not be checked is not deleted and keeps what it names', async () => {
    getResource.mockImplementation(async (p: { resourceType: string }) => {
      if (p.resourceType === 'clusterrolebindings') throw new Error('forbidden: cannot get clusterrolebindings')
      return {}
    })
    executeDelete.mockImplementation(deleteAllOk)

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false))

    expect(executeDelete).toHaveBeenCalledTimes(1) // no binding pass: nothing to delete there
    expect(names(executeDelete.mock.calls[0][0])).toEqual(['pods/debug-pod'])
    const kept = updateBulkNodeStatus.mock.calls.filter((c) => String(c[3]).startsWith('kept:'))
    expect(kept.map((c) => c[3])).toEqual([
      'kept: clusterrolebindings/vorp-debug-admin could not be checked',
      'kept: clusterrolebindings/vorp-debug-admin could not be checked',
    ])
  })

  test('same-named ServiceAccount and Pod each get their own status (the type tells them apart)', async () => {
    executeDelete.mockImplementation(deleteAllOk)
    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(SHELL_SET, 'c1', ref(false))

    const done = updateBulkNodeStatus.mock.calls.filter((c) => c[2] === 'done').map((c) => c[1]).sort()
    expect(done).toEqual([
      'pods/team-a/vorp-shell-abc',
      'rolebindings/team-a/vorp-shell-abc',
      'serviceaccounts/team-a/vorp-shell-abc',
    ])
  })

  test('deleteParams reach every pass', async () => {
    executeDelete.mockImplementation(deleteAllOk)
    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false), undefined, { deleteParams: { gracePeriodSeconds: 1 } })
    expect(executeDelete.mock.calls.map((c) => c[1])).toEqual([{ gracePeriodSeconds: 1 }, { gracePeriodSeconds: 1 }])
  })

  test('a first pass that throws deletes nothing else', async () => {
    executeDelete.mockRejectedValueOnce(new Error('stream broke'))

    const { deleteManifestResources } = useManifestDelete()
    await deleteManifestResources(NODE_SET, 'c1', ref(false))

    expect(executeDelete).toHaveBeenCalledTimes(1)
    expect(errorSpy).toHaveBeenCalledWith('Delete failed', 'stream broke')
  })
})
