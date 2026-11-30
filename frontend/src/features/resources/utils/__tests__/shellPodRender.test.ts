/**
 * shellPodRender.test.ts — Shell pod set names and namespace: the name
 * rule, the anonymous id, the render over the template and over a person's
 * edited copy, and the two manifest helpers (drop a kind, the `-chk` probe).
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { parseAllDocuments } from 'yaml'
import { fnv1aHex } from '@/lib/fnv1a'
import {
  sanitizeNamePart,
  shellPodId,
  shellPodName,
  renderShellManifest,
  removeDocsByKind,
  renamePodForCheck,
  __resetShellPodIdForTests,
  SHELL_POD_ID_KEY,
  SHELL_OWNER_LABEL,
  MANAGED_BY_LABEL,
  OWNER_ANNOTATION,
} from '../shellPodRender'

/** The parts of a rendered document the assertions read. */
interface Obj {
  kind?: string
  metadata: {
    name?: string
    namespace?: string
    labels: Record<string, string>
    annotations?: Record<string, string>
  }
  roleRef?: Record<string, string>
  subjects: Array<Record<string, string>>
  spec: { serviceAccountName?: string }
  foo?: string
}

const docs = (yaml: string): Obj[] => parseAllDocuments(yaml).map((d) => d.toJS() as Obj).filter(Boolean)
const byKind = (yaml: string, kind: string): Obj => docs(yaml).find((d) => d.kind === kind)!

// Cluster-scoped kinds for the discovery check.
const CLUSTER_SCOPED = new Set(['namespaces', 'clusterrolebindings', 'clusterroles', 'nodes'])
const isNamespaced = (rt: string) => !CLUSTER_SCOPED.has(rt)

const TEMPLATE = `# Shell pod — comment kept in the template, lost in the applied manifest
apiVersion: v1
kind: ServiceAccount
metadata:
  name: vorp-shell
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: vorp-shell
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: edit
subjects:
  - kind: ServiceAccount
    name: vorp-shell
---
apiVersion: v1
kind: Pod
metadata:
  name: vorp-shell
  labels:
    app.kubernetes.io/managed-by: vorpilot
spec:
  serviceAccountName: vorp-shell
  containers:
    - name: shell
      image: ghcr.io/vortilis/vorp-shell:1.35.9
`

function memoryStorage(initial: Record<string, string> = {}) {
  const data = new Map(Object.entries(initial))
  return {
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
    data,
  }
}

const throwingStorage = {
  getItem: () => { throw new Error('SecurityError') },
  setItem: () => { throw new Error('SecurityError') },
}

beforeEach(() => __resetShellPodIdForTests())

describe('sanitizeNamePart', () => {
  it('keeps [a-z0-9-] only, lowercased, without repeated or edge dashes', () => {
    expect(sanitizeNamePart('Alice@Corp.COM')).toBe('alice-corp-com')
    expect(sanitizeNamePart('--a__b..c--')).toBe('a-b-c')
  })

  it('is empty when nothing ASCII survives', () => {
    expect(sanitizeNamePart('пользователь')).toBe('')
  })

  it('cuts at 45 chars and drops a dash left at the cut', () => {
    const cut = sanitizeNamePart(`${'a'.repeat(44)}-bbbb`)
    expect(cut).toBe('a'.repeat(44))
    expect(sanitizeNamePart('x'.repeat(80))).toHaveLength(45)
  })
})

describe('shellPodId', () => {
  it('is null while the identity is unknown, and touches no storage', () => {
    const storage = memoryStorage()
    expect(shellPodId('unknown', '', storage)).toBeNull()
    expect(storage.data.size).toBe(0)
  })

  it('derives a known user\'s id from the OIDC name: part + hash of the original', () => {
    expect(shellPodId('user', 'alice@corp.com')).toBe(`alice-corp-com-${fnv1aHex('alice@corp.com').slice(0, 6)}`)
    expect(shellPodId('user', 'alice.b')).not.toBe(shellPodId('user', 'alice-b'))
    expect(shellPodId('user', 'alice@corp.com')).toBe(shellPodId('user', 'alice@corp.com'))
  })

  it('uses the hash alone when the name has no ASCII', () => {
    expect(shellPodId('user', 'пользователь')).toBe(fnv1aHex('пользователь').slice(0, 6))
  })

  it('keeps every name within the 63-char DNS label limit', () => {
    const id = shellPodId('user', `${'very-long-name.'.repeat(10)}@example.com`)!
    expect(shellPodName(id).length).toBeLessThanOrEqual(63)
    expect(shellPodName(id)).toMatch(/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/)
  })

  it('creates the anonymous id once and reads it back', () => {
    const storage = memoryStorage()
    const id = shellPodId('anonymous', '', storage)!
    expect(id).toMatch(/^[0-9a-f]{8}$/)
    expect(storage.data.get(SHELL_POD_ID_KEY)).toBe(id)
    __resetShellPodIdForTests()
    expect(shellPodId('anonymous', '', storage)).toBe(id)
  })

  it('replaces a stored value that is not an id', () => {
    const storage = memoryStorage({ [SHELL_POD_ID_KEY]: 'not an id' })
    const id = shellPodId('anonymous', '', storage)!
    expect(id).toMatch(/^[0-9a-f]{8}$/)
    expect(storage.data.get(SHELL_POD_ID_KEY)).toBe(id)
  })

  it('keeps an in-memory id when storage throws', () => {
    const id = shellPodId('anonymous', '', throwingStorage)!
    expect(id).toMatch(/^[0-9a-f]{8}$/)
    expect(shellPodId('anonymous', '', throwingStorage)).toBe(id)
  })
})

describe('renderShellManifest', () => {
  it('puts the template set into the namespace under vorp-shell-<id>', () => {
    const out = renderShellManifest(TEMPLATE, { id: 'abc12345', namespace: 'team-a', isNamespaced })

    const sa = byKind(out, 'ServiceAccount')
    const rb = byKind(out, 'RoleBinding')
    const pod = byKind(out, 'Pod')
    for (const d of [sa, rb, pod]) {
      expect(d.metadata.name).toBe('vorp-shell-abc12345')
      expect(d.metadata.namespace).toBe('team-a')
      expect(d.metadata.labels[SHELL_OWNER_LABEL]).toBe('abc12345')
      expect(d.metadata.labels[MANAGED_BY_LABEL]).toBe('vorpilot')
      expect(d.metadata.annotations).toBeUndefined()
    }
    expect(rb.subjects).toEqual([{ kind: 'ServiceAccount', name: 'vorp-shell-abc12345', namespace: 'team-a' }])
    expect(rb.roleRef).toEqual({ apiGroup: 'rbac.authorization.k8s.io', kind: 'ClusterRole', name: 'edit' })
    expect(pod.spec.serviceAccountName).toBe('vorp-shell-abc12345')
  })

  it('records the OIDC name as an annotation for a known user', () => {
    const out = renderShellManifest(TEMPLATE, { id: 'alice-1a2b3c', namespace: 'ns', owner: 'alice@corp.com', isNamespaced })
    for (const d of docs(out)) expect(d.metadata.annotations?.[OWNER_ANNOTATION]).toBe('alice@corp.com')
  })

  it('points the binding at the ServiceAccount\'s explicit namespace', () => {
    const edited = TEMPLATE.replace('kind: ServiceAccount\nmetadata:\n  name: vorp-shell', 'kind: ServiceAccount\nmetadata:\n  name: vorp-shell\n  namespace: tools')
    const out = renderShellManifest(edited, { id: 'abc12345', namespace: 'team-a', isNamespaced })
    expect(byKind(out, 'ServiceAccount').metadata.namespace).toBe('tools')
    expect(byKind(out, 'RoleBinding').subjects[0].namespace).toBe('tools')
  })

  it('leaves what the person renamed alone and tolerates a missing RoleBinding', () => {
    const edited = removeDocsByKind(TEMPLATE, 'RoleBinding').replace(/name: vorp-shell\n  labels/, 'name: my-shell\n  labels')
    const out = renderShellManifest(edited, { id: 'abc12345', namespace: 'team-a', isNamespaced })
    expect(docs(out).map((d) => d.kind)).toEqual(['ServiceAccount', 'Pod'])
    expect(byKind(out, 'Pod').metadata.name).toBe('my-shell')
    expect(byKind(out, 'Pod').spec.serviceAccountName).toBe('vorp-shell-abc12345')
  })

  it('does not put a namespace on a cluster-scoped document the person added', () => {
    const withCrb = `${TEMPLATE}---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: vorp-shell-view
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
  - kind: ServiceAccount
    name: vorp-shell
`
    const out = renderShellManifest(withCrb, { id: 'abc12345', namespace: 'team-a', isNamespaced })
    const crb = byKind(out, 'ClusterRoleBinding')
    expect(crb.metadata.namespace).toBeUndefined()
    expect(crb.metadata.name).toBe('vorp-shell-view')
    expect(crb.subjects[0]).toEqual({ kind: 'ServiceAccount', name: 'vorp-shell-abc12345', namespace: 'team-a' })
  })

  it('passes a document without kind through untouched', () => {
    const out = renderShellManifest(`${TEMPLATE}---\nfoo: bar\n`, { id: 'abc12345', namespace: 'ns', isNamespaced })
    expect(docs(out).at(-1)).toEqual({ foo: 'bar' })
  })
})

describe('removeDocsByKind', () => {
  it('drops every document of the kind and keeps the others', () => {
    const out = removeDocsByKind(TEMPLATE, 'RoleBinding')
    expect(docs(out).map((d) => d.kind)).toEqual(['ServiceAccount', 'Pod'])
  })
})

describe('renamePodForCheck', () => {
  it('returns the named Pod alone, renamed <name>-chk, in its namespace', () => {
    const rendered = renderShellManifest(TEMPLATE, { id: 'abc12345', namespace: 'team-a', isNamespaced })
    const probe = renamePodForCheck(rendered, 'vorp-shell-abc12345')!
    const all = docs(probe)
    expect(all).toHaveLength(1)
    expect(all[0].kind).toBe('Pod')
    expect(all[0].metadata.name).toBe('vorp-shell-abc12345-chk')
    expect(all[0].metadata.namespace).toBe('team-a')
    expect(all[0].spec.serviceAccountName).toBe('vorp-shell-abc12345')
  })

  it('is null when the manifest has no such Pod', () => {
    expect(renamePodForCheck(TEMPLATE, 'debug-pod')).toBeNull()
  })
})
