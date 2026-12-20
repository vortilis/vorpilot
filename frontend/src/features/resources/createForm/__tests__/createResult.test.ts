/**
 * createResult.test.ts — the create form reads the server's answer:
 * only CREATED is success (an older hub's SSA answer is not), an occupied name
 * lands on the name field, validation causes on the field path the form's
 * route gives (naming the rest of a deeper path), the rest — and a refusal
 * without causes, and an empty result list — as general errors.
 */
import { describe, it, expect } from 'vitest'
import { HUB_TOO_OLD, readCreateAnswer } from '../createResult'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types'

const subject = { kind: 'Deployment', name: 'api', namespace: 'team-a' }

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

describe('readCreateAnswer', () => {
  const route = (cause: string) => (cause.replace(/^\./, '').startsWith('spec.replicas') ? 'spec.replicas' : null)

  it('CREATED is success; anything else from an older hub is reported', () => {
    expect(readCreateAnswer(response({ action: 'CREATED' }), subject, route)).toEqual({ ok: true })
    for (const action of ['UPDATED', 'UNCHANGED', 'ACTION_UNSPECIFIED']) {
      expect(readCreateAnswer(response({ action }), subject, route)).toEqual({ ok: false, errors: {}, general: [HUB_TOO_OLD] })
    }
    expect(readCreateAnswer(response({ status: 'UNCHANGED', action: 'UNCHANGED' }), subject, route).ok).toBe(false)
  })

  it('puts causes on the path route gives, the first one per path; the rest stay general', () => {
    const answer = readCreateAnswer(response({
      status: 'FAILED', reason: 'Invalid',
      fieldErrors: [
        { field: '.spec.replicas', message: 'must be >= 0', type: 'FieldValueInvalid' },
        { field: 'spec.replicas', message: 'second', type: 'FieldValueInvalid' },
        { field: 'spec.paused', message: 'nope', type: 'FieldValueInvalid' },
      ],
    }), subject, route)
    expect(answer).toEqual({ ok: false, errors: { 'spec.replicas': 'must be >= 0' }, general: ['spec.paused: nope'] })
  })

  it('names the field when a cause lands above it', () => {
    const answer = readCreateAnswer(response({
      status: 'FAILED', reason: 'Invalid',
      fieldErrors: [{ field: 'spec.replicasExtra.deep', message: 'odd', type: 'FieldValueInvalid' }],
    }), subject, () => 'spec')
    expect(answer).toEqual({ ok: false, errors: { spec: 'replicasExtra.deep: odd' }, general: [] })
    const mapKey = readCreateAnswer(response({
      status: 'FAILED', reason: 'Invalid',
      fieldErrors: [{ field: 'spec.resources.limits[cpu]', message: 'must be greater', type: 'FieldValueInvalid' }],
    }), subject, () => 'spec.resources.limits')
    expect(mapKey).toEqual({ ok: false, errors: { 'spec.resources.limits': 'cpu: must be greater' }, general: [] })
  })

  it('rewrites a cause path the server spells apart before it lands, and names the rest from it', () => {
    const size = 'spec.resources.requests.storage'
    const routeSize = (cause: string) => (cause.startsWith('spec.resources') ? size : null)
    const alias = (cause: string) => cause.replace('resources[storage]', 'resources.requests.storage')
    const answer = readCreateAnswer(response({
      status: 'FAILED', reason: 'Invalid',
      fieldErrors: [{ field: 'spec.resources[storage]', message: 'must be greater than zero', type: 'FieldValueInvalid' }],
    }), subject, routeSize, alias)
    expect(answer).toEqual({ ok: false, errors: { [size]: 'must be greater than zero' }, general: [] })
  })

  it('an occupied name lands on metadata.name', () => {
    const answer = readCreateAnswer(response({ status: 'FAILED', reason: 'AlreadyExists' }), subject, route)
    expect(answer).toEqual({ ok: false, errors: { 'metadata.name': 'Deployment "api" already exists in team-a' }, general: [] })
  })

  it('a refusal without causes shows the server message', () => {
    expect(readCreateAnswer(response({ status: 'FAILED', reason: 'Forbidden', errorMessage: 'forbidden: no' }), subject, route))
      .toEqual({ ok: false, errors: {}, general: ['forbidden: no'] })
  })

  it('no result at all shows the response message', () => {
    expect(readCreateAnswer(response(null, 'failed to parse manifest'), subject, route))
      .toEqual({ ok: false, errors: {}, general: ['failed to parse manifest'] })
  })
})
