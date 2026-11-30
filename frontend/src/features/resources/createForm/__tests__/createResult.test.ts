/**
 * createResult.test.ts — the create form reads the server's answer:
 * only CREATED is success (an older hub's SSA answer is not), an occupied name
 * lands on the name field, validation causes on their fields — metadata fields
 * first, then the nodes of a schema form — the rest, and an empty result list,
 * as general errors.
 */
import { describe, it, expect } from 'vitest'
import { formFor } from '../curatedForms'
import { HUB_TOO_OLD, interpretCreateResponse } from '../createResult'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types'

const form = formFor({ group: 'apps', version: 'v1', kind: 'Deployment', namespaced: true })
const subject = { kind: 'Deployment', name: 'api', namespace: 'team-a' }
const none = { fieldErrors: {}, schemaErrors: {} }

function response(result: Partial<ResourceApplyResult> | null, message = ''): ApplyManifestResponse {
  return {
    success: result?.status !== 'FAILED',
    status: result?.status ?? 'FAILED',
    message,
    results: result ? [{
      documentIndex: 0, apiVersion: 'apps/v1', kind: 'Deployment', name: 'api', namespace: 'team-a',
      status: 'SUCCESS', ...result,
    }] : [],
  }
}

describe('interpretCreateResponse', () => {
  it('CREATED is success', () => {
    expect(interpretCreateResponse(response({ action: 'CREATED' }), form, subject)).toEqual({ ok: true })
  })

  it('an older hub applying it as SSA is reported, not taken for a creation', () => {
    for (const action of ['UPDATED', 'UNCHANGED', 'ACTION_UNSPECIFIED']) {
      expect(interpretCreateResponse(response({ action }), form, subject))
        .toEqual({ ok: false, ...none, general: [HUB_TOO_OLD] })
    }
    expect(interpretCreateResponse(response({ status: 'UNCHANGED', action: 'UNCHANGED' }), form, subject).ok).toBe(false)
  })

  it('an occupied name goes to the name field', () => {
    const outcome = interpretCreateResponse(response({ status: 'FAILED', reason: 'AlreadyExists', errorMessage: 'exists' }), form, subject)
    expect(outcome).toEqual({ ok: false, ...none, fieldErrors: { name: 'Deployment "api" already exists in team-a' }, general: [] })
  })

  it('validation causes go to their fields, unknown ones to the general errors', () => {
    const outcome = interpretCreateResponse(response({
      status: 'FAILED', reason: 'Invalid', errorMessage: 'invalid',
      fieldErrors: [
        { field: 'spec.template.spec.containers[0].image', message: 'Required value', type: 'FieldValueRequired' },
        { field: 'spec.strategy.type', message: 'Unsupported value', type: 'FieldValueNotSupported' },
      ],
    }), form, subject)
    expect(outcome).toEqual({
      ok: false,
      ...none,
      fieldErrors: { image: 'Required value' },
      general: ['spec.strategy.type: Unsupported value'],
    })
  })

  it('causes no metadata field holds go to the schema form, the rest stay general', () => {
    const short = formFor({ group: 'apps', version: 'v1', kind: 'StatefulSet', namespaced: true })
    const onScreen = (path: string) => (path.startsWith('spec.selector') ? 'spec.selector' : null)
    const outcome = interpretCreateResponse(response({
      status: 'FAILED', reason: 'Invalid', errorMessage: 'invalid',
      fieldErrors: [
        { field: 'metadata.name', message: 'Invalid value', type: 'FieldValueInvalid' },
        { field: 'spec.selector', message: 'Required value', type: 'FieldValueRequired' },
        { field: 'spec.selector.matchLabels', message: 'second', type: 'FieldValueInvalid' },
        { field: 'spec.serviceName', message: 'Required value', type: 'FieldValueRequired' },
      ],
    }), short, subject, onScreen)
    expect(outcome).toEqual({
      ok: false,
      fieldErrors: { name: 'Invalid value' },
      schemaErrors: { 'spec.selector': 'Required value' },
      general: ['spec.serviceName: Required value'],
    })
  })

  it('a refusal without causes shows the server message', () => {
    expect(interpretCreateResponse(response({ status: 'FAILED', reason: 'Forbidden', errorMessage: 'forbidden: no' }), form, subject))
      .toEqual({ ok: false, ...none, general: ['forbidden: no'] })
  })

  it('no result at all shows the response message', () => {
    expect(interpretCreateResponse(response(null, 'failed to parse manifest'), form, subject))
      .toEqual({ ok: false, ...none, general: ['failed to parse manifest'] })
  })
})
