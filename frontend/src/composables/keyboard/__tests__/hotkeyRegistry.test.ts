/**
 * Unit tests for hotkeyRegistry filter functions.
 * Covers resourceTypes whitelist, excludeResourceTypes blacklist,
 * precedence rules, and resource key normalization.
 */
import { describe, test, expect } from 'vitest'
import {
  getActionsForResourceType,
  isActionAvailable,
  actionSupportsBulk,
} from '../hotkeyRegistry'

describe('hotkeyRegistry', () => {
  describe('getActionsForResourceType', () => {
    test('returns action.delete for deployments', () => {
      const actions = getActionsForResourceType('deployments')
      const ids = actions.map((a) => a.id)
      expect(ids).toContain('action.delete')
    })

    test('does NOT return action.delete for nodes', () => {
      const actions = getActionsForResourceType('nodes')
      const ids = actions.map((a) => a.id)
      expect(ids).not.toContain('action.delete')
    })

    test('does NOT return action.delete for core.nodes (full key)', () => {
      const actions = getActionsForResourceType('core.nodes')
      const ids = actions.map((a) => a.id)
      expect(ids).not.toContain('action.delete')
    })

    test('returns node-specific actions for nodes', () => {
      const actions = getActionsForResourceType('nodes')
      const ids = actions.map((a) => a.id)
      expect(ids).toContain('action.cordon')
      expect(ids).toContain('action.uncordon')
      expect(ids).toContain('action.drain')
    })

    test('returns universal actions (no resourceTypes) for any type', () => {
      const actions = getActionsForResourceType('configmaps')
      const ids = actions.map((a) => a.id)
      expect(ids).toContain('action.edit')
      expect(ids).toContain('action.yaml')
    })

    test('returns action.delete for pods', () => {
      const actions = getActionsForResourceType('pods')
      const ids = actions.map((a) => a.id)
      expect(ids).toContain('action.delete')
    })

    test('still returns universal actions for nodes (e.g. action.label)', () => {
      // action.label has no resourceTypes and no excludeResourceTypes
      const actions = getActionsForResourceType('nodes')
      const ids = actions.map((a) => a.id)
      expect(ids).toContain('action.label')
    })
  })

  describe('isActionAvailable', () => {
    test('returns false for action.delete on nodes', () => {
      expect(isActionAvailable('action.delete', 'nodes')).toBe(false)
    })

    test('returns false for action.delete on core.nodes', () => {
      expect(isActionAvailable('action.delete', 'core.nodes')).toBe(false)
    })

    test('returns true for action.delete on deployments', () => {
      expect(isActionAvailable('action.delete', 'deployments')).toBe(true)
    })

    test('returns true for action.delete on pods', () => {
      expect(isActionAvailable('action.delete', 'pods')).toBe(true)
    })

    test('returns false for non-existent hotkey id', () => {
      expect(isActionAvailable('action.nonexistent', 'pods')).toBe(false)
    })

    test('returns true for universal action on any type', () => {
      expect(isActionAvailable('action.edit', 'nodes')).toBe(true)
      expect(isActionAvailable('action.edit', 'pods')).toBe(true)
      expect(isActionAvailable('action.edit', 'configmaps')).toBe(true)
    })

    test('returns false for whitelisted action on wrong type', () => {
      expect(isActionAvailable('action.logs', 'configmaps')).toBe(false)
    })
  })

  describe('actionSupportsBulk', () => {
    test('returns true for action.delete (supports bulk)', () => {
      expect(actionSupportsBulk('action.delete')).toBe(true)
    })

    test('returns false for action.exec (single only)', () => {
      expect(actionSupportsBulk('action.exec')).toBe(false)
    })
  })
})
