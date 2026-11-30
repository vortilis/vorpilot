/**
 * webhookKpis.test.ts — Unit tests for computeWebhookKpis.
 *
 * Pure function tests — no Vue dependencies.
 * Covers: empty spec, single/mixed failure policies, sideEffects variations.
 */

import { describe, test, expect } from 'vitest'
import { computeWebhookKpis } from '../statusKpiUtils'

describe('computeWebhookKpis', () => {
  test('returns 0 webhooks for empty spec', () => {
    const items = computeWebhookKpis(undefined)
    expect(items.find(i => i.label === 'Webhooks')?.value).toBe('0')
    expect(items.find(i => i.label === 'Failure Policy')?.value).toBe('—')
  })

  test('returns 0 webhooks for spec without webhooks field', () => {
    const items = computeWebhookKpis({})
    expect(items.find(i => i.label === 'Webhooks')?.value).toBe('0')
  })

  test('counts webhooks correctly', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Fail', sideEffects: 'None' },
        { name: 'wh2', failurePolicy: 'Fail', sideEffects: 'None' },
        { name: 'wh3', failurePolicy: 'Fail', sideEffects: 'None' },
      ],
    })
    expect(items.find(i => i.label === 'Webhooks')?.value).toBe('3')
  })

  test('single Fail policy shows "Fail" with warning class', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Fail', sideEffects: 'None' },
      ],
    })
    const fp = items.find(i => i.label === 'Failure Policy')
    expect(fp?.value).toBe('Fail')
    expect(fp?.valueClass).toBe('text-status-warning')
  })

  test('single Ignore policy shows "Ignore" without warning class', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Ignore', sideEffects: 'None' },
        { name: 'wh2', failurePolicy: 'Ignore', sideEffects: 'None' },
      ],
    })
    const fp = items.find(i => i.label === 'Failure Policy')
    expect(fp?.value).toBe('Ignore')
    expect(fp?.valueClass).toBeUndefined()
  })

  test('mixed policies show "Mixed" with warning class', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Fail', sideEffects: 'None' },
        { name: 'wh2', failurePolicy: 'Ignore', sideEffects: 'None' },
      ],
    })
    const fp = items.find(i => i.label === 'Failure Policy')
    expect(fp?.value).toBe('Mixed')
    expect(fp?.valueClass).toBe('text-status-warning')
  })

  test('defaults missing failurePolicy to "Fail"', () => {
    const items = computeWebhookKpis({
      webhooks: [{ name: 'wh1', sideEffects: 'None' }],
    })
    const fp = items.find(i => i.label === 'Failure Policy')
    expect(fp?.value).toBe('Fail')
  })

  test('single sideEffects value shows as value string', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Fail', sideEffects: 'None' },
        { name: 'wh2', failurePolicy: 'Fail', sideEffects: 'None' },
      ],
    })
    const se = items.find(i => i.label === 'Side Effects')
    expect(se?.value).toBe('None')
    expect(se?.chips).toBeUndefined()
  })

  test('mixed sideEffects values show as chips array', () => {
    const items = computeWebhookKpis({
      webhooks: [
        { name: 'wh1', failurePolicy: 'Fail', sideEffects: 'None' },
        { name: 'wh2', failurePolicy: 'Fail', sideEffects: 'NoneOnDryRun' },
      ],
    })
    const se = items.find(i => i.label === 'Side Effects')
    expect(se?.chips).toContain('None')
    expect(se?.chips).toContain('NoneOnDryRun')
    expect(se?.value).toBeUndefined()
  })

  test('defaults missing sideEffects to "Unknown"', () => {
    const items = computeWebhookKpis({
      webhooks: [{ name: 'wh1', failurePolicy: 'Fail' }],
    })
    const se = items.find(i => i.label === 'Side Effects')
    expect(se?.value).toBe('Unknown')
  })

  test('no Side Effects item when spec has no webhooks', () => {
    const items = computeWebhookKpis({ webhooks: [] })
    const se = items.find(i => i.label === 'Side Effects')
    expect(se).toBeUndefined()
  })
})
