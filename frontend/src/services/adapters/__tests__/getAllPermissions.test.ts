/**
 * getAllPermissions.test.ts — the permissions report on both transports: the
 * whole report without a list of namespaces, or only the listed ones; the answer
 * keeps what was not checked and what is known about the list of namespaces.
 */
import { describe, it, expect, vi } from 'vitest'
import { create } from '@bufbuild/protobuf'
import type { Client } from '@connectrpc/connect'
import { GetAllPermissionsResponseSchema, type AuthService } from '@/gen/scout/v1/auth_pb'

const { GetAllPermissions } = vi.hoisted(() => ({ GetAllPermissions: vi.fn() }))
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ EventsOn: vi.fn() }))
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({ GetAllPermissions }))

import { getAllPermissions as wailsGet } from '../wails-sessions'
import { getAllPermissions as grpcWebGet } from '../grpcWeb-sessions'

describe('getAllPermissions', () => {
  it('Wails: always passes a list', async () => {
    GetAllPermissions.mockResolvedValue({})
    await wailsGet('prod')
    await wailsGet('prod', ['slow'])
    expect(GetAllPermissions.mock.calls).toEqual([['prod', []], ['prod', ['slow']]])
  })

  it('gRPC-Web: sends the list and maps the answer', async () => {
    const rules = { resourceRules: [{ verbs: ['get'], apiGroups: [''], resources: ['secrets'], resourceNames: ['db'] }], incomplete: true }
    const client = {
      getAllPermissions: vi.fn().mockResolvedValue(create(GetAllPermissionsResponseSchema, {
        clusterScope: {}, namespaces: { 'team-a': rules }, namespaceCount: 2, uncheckedNamespaces: ['slow'],
        namespacesLimited: true, namespacesTruncated: true, namespacesProblem: 'Refresh in a moment.',
      })),
    }
    const call = (names?: string[]) => grpcWebGet(client as unknown as Client<typeof AuthService>, 'prod', names)
    await expect(call()).resolves.toEqual({
      clusterScope: { resourceRules: [], incomplete: false }, namespaces: { 'team-a': rules },
      namespaceCount: 2, uncheckedNamespaces: ['slow'],
      namespacesLimited: true, namespacesTruncated: true, namespacesProblem: 'Refresh in a moment.',
    })
    await call(['slow'])
    expect(client.getAllPermissions.mock.calls).toEqual([[{ clusterId: 'prod', namespaces: [] }], [{ clusterId: 'prod', namespaces: ['slow'] }]])
  })
})
