/**
 * builtinTemplates.content.test.ts — guards the two built-in template files
 * themselves, not copies: the Shell set must stay within the
 * "restricted" Pod Security Standard with no host access and no fixed UID; both
 * pods stop after 4 hours, use a pinned image pulled IfNotPresent, and keep the
 * names the deploy/undeploy logic renders and deletes.
 */
import { describe, it, expect } from 'vitest'
import { parseAllDocuments } from 'yaml'
import shellPodYaml from '@/assets/templates/shell-pod.yaml?raw'
import debugPodYaml from '@/assets/templates/debug-pod.yaml?raw'

interface K8sDoc {
  kind: string
  metadata: { name: string; namespace?: string }
  roleRef?: { kind: string; name: string }
  subjects?: Array<{ kind: string; name: string; namespace?: string }>
  spec?: {
    serviceAccountName?: string
    activeDeadlineSeconds?: number
    hostPID?: boolean
    hostIPC?: boolean
    hostNetwork?: boolean
    securityContext?: {
      runAsNonRoot?: boolean
      runAsUser?: number
      seccompProfile?: { type: string }
      sysctls?: Array<{ name: string; value: string }>
    }
    containers?: Array<{
      image: string
      imagePullPolicy?: string
      securityContext?: {
        privileged?: boolean
        runAsUser?: number
        allowPrivilegeEscalation?: boolean
        capabilities?: { drop?: string[]; add?: string[] }
      }
    }>
    volumes?: Array<{ hostPath?: unknown }>
  }
}

const docs = (yaml: string) => parseAllDocuments(yaml).map((d) => d.toJS() as K8sDoc)
const byKind = (yaml: string, kind: string) => docs(yaml).find((d) => d.kind === kind)!

describe('shell-pod.yaml', () => {
  const pod = byKind(shellPodYaml, 'Pod')
  const container = pod.spec!.containers![0]

  it('names every object vorp-shell and leaves the namespace to the deploy', () => {
    expect(docs(shellPodYaml).map((d) => `${d.kind}/${d.metadata.name}`)).toEqual([
      'ServiceAccount/vorp-shell', 'RoleBinding/vorp-shell', 'Pod/vorp-shell',
    ])
    expect(docs(shellPodYaml).every((d) => d.metadata.namespace === undefined)).toBe(true)
    expect(pod.spec!.serviceAccountName).toBe('vorp-shell')
    expect(byKind(shellPodYaml, 'RoleBinding').subjects).toEqual([{ kind: 'ServiceAccount', name: 'vorp-shell' }])
  })

  it('binds the built-in edit role', () => {
    expect(byKind(shellPodYaml, 'RoleBinding').roleRef).toMatchObject({ kind: 'ClusterRole', name: 'edit' })
  })

  it('has no host access and no privilege', () => {
    expect(pod.spec!.hostPID ?? false).toBe(false)
    expect(pod.spec!.hostIPC ?? false).toBe(false)
    expect(pod.spec!.hostNetwork ?? false).toBe(false)
    expect((pod.spec!.volumes ?? []).some((v) => v.hostPath)).toBe(false)
    expect(container.securityContext?.privileged ?? false).toBe(false)
    expect(container.securityContext?.capabilities?.add).toBeUndefined()
  })

  it('meets the restricted Pod Security Standard, without a fixed UID', () => {
    expect(pod.spec!.securityContext).toMatchObject({ runAsNonRoot: true, seccompProfile: { type: 'RuntimeDefault' } })
    expect(pod.spec!.securityContext!.runAsUser).toBeUndefined()
    expect(container.securityContext?.runAsUser).toBeUndefined()
    expect(container.securityContext).toMatchObject({ allowPrivilegeEscalation: false, capabilities: { drop: ['ALL'] } })
    expect(pod.spec!.securityContext!.sysctls).toEqual([{ name: 'net.ipv4.ping_group_range', value: '0 2147483647' }])
  })

  it('stops after 4 hours and uses the pinned shell image', () => {
    expect(pod.spec!.activeDeadlineSeconds).toBe(14400)
    expect(container.image).toBe('ghcr.io/vortilis/vorp-shell:1.35.9')
    expect(container.imagePullPolicy).toBe('IfNotPresent')
  })
})

describe('debug-pod.yaml', () => {
  const pod = byKind(debugPodYaml, 'Pod')
  const container = pod.spec!.containers![0]

  it('keeps the names the undeploy and the binding rule rely on', () => {
    expect(docs(debugPodYaml).map((d) => `${d.kind}/${d.metadata.name}`)).toEqual([
      'Namespace/vorp-debug', 'ServiceAccount/vorp-debug', 'ClusterRoleBinding/vorp-debug-admin', 'Pod/debug-pod',
    ])
    expect(byKind(debugPodYaml, 'ClusterRoleBinding').subjects).toEqual([
      { kind: 'ServiceAccount', name: 'vorp-debug', namespace: 'vorp-debug' },
    ])
  })

  it('stops after 4 hours and uses the pinned debug image', () => {
    expect(pod.spec!.activeDeadlineSeconds).toBe(14400)
    expect(container.image).toBe('ghcr.io/vortilis/vorp-debug:1.35.9')
    expect(container.imagePullPolicy).toBe('IfNotPresent')
  })
})
