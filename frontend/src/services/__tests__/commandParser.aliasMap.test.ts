/**
 * Unit tests for commandParser aliasMap extension
 *
 * Tests cover:
 * - parseCommand with custom aliasMap parameter
 * - getCommandSuggestions with aliasMap option
 * - Custom alias precedence over built-in aliases
 * - Backward compatibility when aliasMap not provided
 */

import { describe, test, expect } from 'vitest'
import {
  parseCommand,
  getCommandSuggestions,
  RESOURCE_ALIASES,
} from '../commandParser'

describe('commandParser.aliasMap', () => {
  // ═══════════════════════════════════════════════════════════════════════════
  // parseCommand with aliasMap tests
  // ═══════════════════════════════════════════════════════════════════════════

  describe('parseCommand with custom aliasMap', () => {
    test('resolves custom alias when aliasMap provided', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const result = parseCommand('cert', customAliasMap)

      expect(result).toEqual({
        type: 'resource',
        resource: 'cert-manager.io.certificates',
        raw: 'cert',
        valid: true,
      })
    })

    test('falls back to RESOURCE_ALIASES when aliasMap is undefined', () => {
      const result = parseCommand('po')

      expect(result).toEqual({
        type: 'resource',
        resource: 'pods',
        raw: 'po',
        valid: true,
      })
    })

    test('custom alias takes priority over built-in with same key', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        po: 'custom-pods-resource', // Override built-in 'po' -> 'pods'
      }

      const result = parseCommand('po', customAliasMap)

      expect(result).toEqual({
        type: 'resource',
        resource: 'custom-pods-resource',
        raw: 'po',
        valid: true,
      })
    })

    test('returns unknown command when custom alias not found', () => {
      const customAliasMap = {
        cert: 'cert-manager.io.certificates',
        // Note: not spreading RESOURCE_ALIASES, so it's minimal
      }

      const result = parseCommand('pod', customAliasMap)

      expect(result).toEqual({
        type: 'unknown',
        raw: 'pod',
        valid: false,
        error: 'Unknown command: pod',
      })
    })

    test('case-insensitive matching with custom aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const resultLower = parseCommand('cert', customAliasMap)
      const resultUpper = parseCommand('CERT', customAliasMap)
      const resultMixed = parseCommand('Cert', customAliasMap)

      expect(resultLower.resource).toBe('cert-manager.io.certificates')
      expect(resultUpper.resource).toBe('cert-manager.io.certificates')
      expect(resultMixed.resource).toBe('cert-manager.io.certificates')
    })

    test('multiple custom aliases coexist in same aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
        issuer: 'cert-manager.io.issuers',
        route: 'route.openshift.io.routes',
      }

      expect(parseCommand('cert', customAliasMap).resource).toBe(
        'cert-manager.io.certificates'
      )
      expect(parseCommand('issuer', customAliasMap).resource).toBe(
        'cert-manager.io.issuers'
      )
      expect(parseCommand('route', customAliasMap).resource).toBe(
        'route.openshift.io.routes'
      )
    })

    test('special commands (help, quit) work regardless of aliasMap', () => {
      const customAliasMap = { cert: 'cert-manager.io.certificates' }

      const helpResult = parseCommand('help', customAliasMap)
      const quitResult = parseCommand('q', customAliasMap)

      expect(helpResult.type).toBe('help')
      expect(helpResult.valid).toBe(true)
      expect(quitResult.type).toBe('quit')
      expect(quitResult.valid).toBe(true)
    })

    test('argument commands (ns, ctx) work regardless of aliasMap', () => {
      const customAliasMap = { cert: 'cert-manager.io.certificates' }

      const nsResult = parseCommand('ns default', customAliasMap)
      const ctxResult = parseCommand('ctx my-cluster', customAliasMap)

      expect(nsResult.type).toBe('namespace')
      expect(nsResult.namespace).toBe('default')
      expect(nsResult.valid).toBe(true)
      expect(ctxResult.type).toBe('context')
      expect(ctxResult.context).toBe('my-cluster')
      expect(ctxResult.valid).toBe(true)
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // getCommandSuggestions with aliasMap tests
  // ═══════════════════════════════════════════════════════════════════════════

  describe('getCommandSuggestions with aliasMap option', () => {
    test('includes custom alias in suggestions', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const suggestions = getCommandSuggestions('cert', {
        aliasMap: customAliasMap,
      })

      expect(suggestions.length).toBeGreaterThan(0)
      expect(suggestions[0].label).toBe('cert')
      expect(suggestions[0].value).toBe('cert-manager.io.certificates')
    })

    test('shows custom alias in matching prefix results', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      // Search for 'c' which should match both 'cert' and 'cm'
      const suggestions = getCommandSuggestions('c', {
        aliasMap: customAliasMap,
      })

      const certSuggestion = suggestions.find((s) => s.label === 'cert')
      expect(certSuggestion).toBeDefined()
      expect(certSuggestion?.value).toBe('cert-manager.io.certificates')
    })

    test('uses RESOURCE_ALIASES when aliasMap not provided (backward compat)', () => {
      const suggestionsWithout = getCommandSuggestions('po')
      const suggestionsWith = getCommandSuggestions('po', {})

      // Both should include 'po' -> 'pods'
      const poSuggestionWithout = suggestionsWithout.find((s) => s.label === 'po')
      const poSuggestionWith = suggestionsWith.find((s) => s.label === 'po')

      expect(poSuggestionWithout).toBeDefined()
      expect(poSuggestionWith).toBeDefined()
      expect(poSuggestionWithout?.value).toBe('pods')
      expect(poSuggestionWith?.value).toBe('pods')
    })

    test('custom alias takes priority in suggestions', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        po: 'custom-pods-resource',
      }

      const suggestions = getCommandSuggestions('po', {
        aliasMap: customAliasMap,
      })

      const poSuggestion = suggestions.find((s) => s.label === 'po')
      expect(poSuggestion).toBeDefined()
      expect(poSuggestion?.value).toBe('custom-pods-resource')
    })

    test('multiple custom aliases appear in suggestions', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
        issuer: 'cert-manager.io.issuers',
      }

      // Search for partial match
      const suggestions = getCommandSuggestions('i', {
        aliasMap: customAliasMap,
      })

      const issuerSuggestion = suggestions.find((s) => s.label === 'issuer')
      expect(issuerSuggestion).toBeDefined()
      expect(issuerSuggestion?.value).toBe('cert-manager.io.issuers')
    })

    test('empty input with custom aliasMap shows popular resources', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const suggestions = getCommandSuggestions('', {
        aliasMap: customAliasMap,
      })

      // Empty input should show popular resources (po, deploy, svc, etc.)
      expect(suggestions.length).toBeGreaterThan(0)
      const popularLabels = suggestions.map((s) => s.label)
      expect(popularLabels).toContain('po')
      expect(popularLabels).toContain('deploy')
    })

    test('namespace command suggestions work with custom aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const suggestions = getCommandSuggestions('ns ', {
        aliasMap: customAliasMap,
        namespaces: ['default', 'kube-system'],
      })

      expect(suggestions.length).toBeGreaterThan(0)
      const nsLabels = suggestions.map((s) => s.label)
      expect(nsLabels).toContain('ns default')
      expect(nsLabels).toContain('ns kube-system')
    })

    test('context command suggestions work with custom aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const suggestions = getCommandSuggestions('ctx ', {
        aliasMap: customAliasMap,
        clusters: ['cluster-1', 'cluster-2'],
      })

      expect(suggestions.length).toBeGreaterThan(0)
      const ctxLabels = suggestions.map((s) => s.label)
      expect(ctxLabels).toContain('ctx cluster-1')
      expect(ctxLabels).toContain('ctx cluster-2')
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Edge cases and integration tests
  // ═══════════════════════════════════════════════════════════════════════════

  describe('edge cases and integration', () => {
    test('empty custom aliasMap falls back to default behavior', () => {
      const emptyAliasMap: Record<string, string> = {}

      const result = parseCommand('pod', emptyAliasMap)

      expect(result.type).toBe('unknown')
      expect(result.valid).toBe(false)
    })

    test('whitespace handling with custom aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      const result = parseCommand('  cert  ', customAliasMap)

      expect(result.type).toBe('resource')
      expect(result.resource).toBe('cert-manager.io.certificates')
      expect(result.valid).toBe(true)
    })

    test('suggestion limit (12 max) still applies with custom aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      // Search for 'c' which matches many aliases
      const suggestions = getCommandSuggestions('', {
        aliasMap: customAliasMap,
      })

      expect(suggestions.length).toBeLessThanOrEqual(12)
    })

    test('custom and built-in aliases coexist when spread into aliasMap', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES, // Get all built-in aliases
        customcert: 'custom-certs', // Add custom alias
      }

      // Built-in alias should still work
      expect(parseCommand('po', customAliasMap).resource).toBe('pods')
      // Custom alias should work
      expect(parseCommand('customcert', customAliasMap).resource).toBe('custom-certs')
    })

    test('parseCommand and getCommandSuggestions use same aliasMap consistently', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'cert-manager.io.certificates',
      }

      // Parse the command
      const parseResult = parseCommand('cert', customAliasMap)

      // Get suggestions for the same input
      const suggestions = getCommandSuggestions('cert', {
        aliasMap: customAliasMap,
      })

      // Both should resolve to the same resource
      expect(parseResult.resource).toBe('cert-manager.io.certificates')
      expect(suggestions[0]?.value).toBe('cert-manager.io.certificates')
    })

    test('handles aliases with dots and dashes (CRD names)', () => {
      const customAliasMap = {
        ...RESOURCE_ALIASES,
        cert: 'certmanagers.cert-manager.io/v1',
        route: 'routes.route.openshift.io/v1',
      }

      const certResult = parseCommand('cert', customAliasMap)
      const routeResult = parseCommand('route', customAliasMap)

      expect(certResult.resource).toBe('certmanagers.cert-manager.io/v1')
      expect(routeResult.resource).toBe('routes.route.openshift.io/v1')
    })
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // RESOURCE_ALIASES export validation
  // ═══════════════════════════════════════════════════════════════════════════

  describe('RESOURCE_ALIASES export', () => {
    test('exports RESOURCE_ALIASES constant', () => {
      expect(RESOURCE_ALIASES).toBeDefined()
      expect(typeof RESOURCE_ALIASES).toBe('object')
    })

    test('RESOURCE_ALIASES contains standard kubectl aliases', () => {
      expect(RESOURCE_ALIASES.po).toBe('pods')
      expect(RESOURCE_ALIASES.deploy).toBe('deployments')
      expect(RESOURCE_ALIASES.svc).toBe('services')
      expect(RESOURCE_ALIASES.cm).toBe('configmaps')
      expect(RESOURCE_ALIASES.secret).toBe('secrets')
    })

    test('RESOURCE_ALIASES is usable as base for custom map', () => {
      const customMap: Record<string, string> = {
        ...RESOURCE_ALIASES,
        newcustom: 'new.custom.resource',
      }

      // Verify spread works and custom entry exists
      expect(customMap['po']).toBe('pods')
      expect(customMap['newcustom']).toBe('new.custom.resource')
      expect(Object.keys(customMap).length).toBeGreaterThan(
        Object.keys(RESOURCE_ALIASES).length
      )
    })
  })
})
