/**
 * resolveShortName.test.ts - Tests for short name resolution utility
 *
 * Mocks discoveryStore, aliasStore, and commandParser to test the 4-level
 * fallback chain in isolation without requiring a real cluster connection.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { resolveShortName } from '../resourceShortName'

// Shared mock store instance returned by every useDiscoveryStore() call
const mockGetResource = vi.fn()
const mockDiscoveryStore = { getResource: mockGetResource }

vi.mock('@/stores/discoveryStore', () => ({
  useDiscoveryStore: () => mockDiscoveryStore,
}))

// Shared mock alias store
const mockCustomAliases = { value: {} as Record<string, string> }
vi.mock('@/stores/aliasStore', () => ({
  useAliasStore: () => ({ customAliases: mockCustomAliases.value }),
}))

// Mock commandParser
const mockGetAliases = vi.fn((_name: string) => [] as string[])
vi.mock('@/services/commandParser', () => ({
  getAliasesForResource: (name: string) => mockGetAliases(name),
}))

describe('resolveShortName', () => {
  beforeEach(() => {
    mockGetResource.mockReset()
    mockGetAliases.mockReset().mockReturnValue([])
    mockCustomAliases.value = {}
  })

  test('returns discovery shortNames[0] when available', () => {
    mockGetResource.mockReturnValue({ shortNames: ['po', 'pod'] })

    expect(resolveShortName('pods')).toBe('po')
  })

  test('falls back to RESOURCE_ALIASES when no discovery data', () => {
    mockGetResource.mockReturnValue(null)
    mockGetAliases.mockReturnValue(['deploy', 'deployment'])

    expect(resolveShortName('deployments')).toBe('deploy')
  })

  test('falls back to truncation when no aliases exist', () => {
    mockGetResource.mockReturnValue(null)
    mockGetAliases.mockReturnValue([])

    expect(resolveShortName('mycustomresources')).toBe('mycu')
  })

  test('handles resource with empty shortNames array', () => {
    mockGetResource.mockReturnValue({ shortNames: [] })
    mockGetAliases.mockReturnValue(['svc', 'service'])

    expect(resolveShortName('services')).toBe('svc')
  })

  test('handles short resource names (< 4 chars) in truncation fallback', () => {
    mockGetResource.mockReturnValue(null)
    mockGetAliases.mockReturnValue([])

    expect(resolveShortName('crd')).toBe('crd')
  })

  test('prefers discovery shortNames over RESOURCE_ALIASES', () => {
    mockGetResource.mockReturnValue({ shortNames: ['apiShort'] })
    mockGetAliases.mockReturnValue(['aliasShort'])

    // Discovery should win even when aliases also available
    expect(resolveShortName('someresource')).toBe('apiShort')
  })

  test('returns custom alias when resourceKey is provided and alias exists', () => {
    mockCustomAliases.value = { cert: 'cert-manager.certificates' }
    mockGetResource.mockReturnValue({ shortNames: ['cert'] })

    // Custom alias should win over discovery
    expect(resolveShortName('certificates', 'cert-manager.certificates')).toBe('cert')
  })

  test('skips custom alias when resourceKey is not provided', () => {
    mockCustomAliases.value = { cert: 'cert-manager.certificates' }
    mockGetResource.mockReturnValue({ shortNames: ['apiShort'] })

    // Without resourceKey, custom alias is not checked
    expect(resolveShortName('certificates')).toBe('apiShort')
  })

  test('falls through when no custom alias matches the resourceKey', () => {
    mockCustomAliases.value = { cert: 'cert-manager.certificates' }
    mockGetResource.mockReturnValue({ shortNames: ['po'] })

    // Different resourceKey — custom alias should not match
    expect(resolveShortName('pods', 'pods')).toBe('po')
  })
})
