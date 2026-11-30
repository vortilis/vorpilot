/**
 * grpcWeb-mappers-workload.test.ts — workload actions over gRPC-Web as the
 * Wails transport has them: SUSPEND/RESUME and their params (an unset Resume
 * default stays unset), an unknown action refused rather than sent as another,
 * and the note and change of a SUCCESS.
 */
import { describe, it, expect } from 'vitest'
import { WorkloadActionType, WorkloadStatusUpdate_Change, WorkloadStatusUpdate_Status } from '@/gen/scout/v1/action_pb.js'
import { buildWorkloadParams, mapWorkloadActionType, mapWorkloadActionUpdate } from '../grpcWeb-mappers-actions'
import type { WorkloadActionRequest } from '../types-actions'

type Update = Parameters<typeof mapWorkloadActionUpdate>[0]

const request = (over: Partial<WorkloadActionRequest>): WorkloadActionRequest =>
  ({ clusterId: 'c', namespace: 'ns', workloadType: 'DEPLOYMENT', action: 'SUSPEND', names: ['web'], ...over })

describe('workload action mapping over gRPC-Web', () => {
  it('maps SUSPEND and RESUME and refuses an unknown action', () => {
    expect(mapWorkloadActionType('SUSPEND')).toBe(WorkloadActionType.SUSPEND)
    expect(mapWorkloadActionType('RESUME')).toBe(WorkloadActionType.RESUME)
    expect(() => mapWorkloadActionType('PAUSE')).toThrow('Unknown workload action: PAUSE')
  })

  it('sends the Suspend and Resume params, an unset default unset', () => {
    expect(buildWorkloadParams(request({ suspendParams: { requireRecord: true } })))
      .toEqual({ case: 'suspend', value: { requireRecord: true } })
    expect(buildWorkloadParams(request({ action: 'RESUME', resumeParams: { defaultReplicas: 2 } })))
      .toEqual({ case: 'resume', value: { defaultReplicas: 2 } })
    expect(buildWorkloadParams(request({ action: 'RESUME', resumeParams: {} })))
      .toEqual({ case: 'resume', value: { defaultReplicas: undefined } })
    // 0 is a value, not "unset"
    expect(buildWorkloadParams(request({ action: 'RESUME', resumeParams: { defaultReplicas: 0 } })))
      .toEqual({ case: 'resume', value: { defaultReplicas: 0 } })
  })

  it('passes the note and change of a SUCCESS, named as the Wails transport names them', () => {
    const update = {
      update: {
        case: 'workloadStatus',
        value: {
          workloadName: 'web', status: WorkloadStatusUpdate_Status.SUCCESS, currentReplicas: 0, targetReplicas: 0,
          errorMessage: '', note: 'already at 0', change: WorkloadStatusUpdate_Change.NONE,
        },
      },
    } as unknown as Update
    expect(mapWorkloadActionUpdate(update)).toEqual({
      case: 'workloadStatus',
      value: expect.objectContaining({ workloadName: 'web', status: 'SUCCESS', note: 'already at 0', change: 'NONE' }),
    })
  })
})
