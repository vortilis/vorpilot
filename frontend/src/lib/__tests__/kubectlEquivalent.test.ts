/**
 * kubectlEquivalent.test.ts — the kubectl command of each action: resource
 * tokens from the app's kinds, one command per cluster and namespace, shell
 * quoting of typed values, --context only where the platform knows it, and
 * delete with the app's grace period.
 */
import { describe, it, expect } from 'vitest'
import {
  contextOfPlatform, cordonCommands, cronJobSuspendCommands, deleteCommands, kubectlResource,
  kubectlTargetOf, labelCommands, mergePatchCommand, portForwardCommand, restartCommands, scaleCommands, setEnvCommand,
  setImageCommand, shellQuote, triggerCronJobCommands, workloadSuspendCommands, type KubectlTarget,
} from '../kubectlEquivalent'

const none = contextOfPlatform(false)
const desktop = contextOfPlatform(true)
const deploy = (name: string, namespace = 'web', clusterId = 'kind-dev'): KubectlTarget =>
  ({ clusterId, kind: 'apps.deployments', name, namespace })

describe('kubectlEquivalent', () => {
  it('turns the app kinds into kubectl resource tokens', () => {
    expect(kubectlResource('apps.deployments')).toBe('deployments.apps')
    expect(kubectlResource('batch.CronJobs')).toBe('cronjobs.batch')
    expect(kubectlResource('cert-manager.io.certificates')).toBe('certificates.cert-manager.io')
    expect(kubectlResource('pods')).toBe('pods')
  })

  it('quotes only what the shell would split or expand', () => {
    expect(shellQuote('nginx:1.27')).toBe('nginx:1.27')
    expect(shellQuote('a b')).toBe("'a b'")
    expect(shellQuote("it's")).toBe(`'it'"'"'s'`)
    expect(shellQuote('$HOME')).toBe("'$HOME'")
    expect(shellQuote('')).toBe("''")
  })

  it('writes --context only on Desktop, where the cluster id is the kubeconfig context', () => {
    expect(restartCommands([deploy('api')], none)).toEqual(['kubectl rollout restart deployments.apps/api -n web'])
    expect(restartCommands([deploy('api')], desktop)).toEqual(['kubectl --context=kind-dev rollout restart deployments.apps/api -n web'])
    expect(restartCommands([deploy('api', 'web', 'arn:aws:eks:eu:1:cluster/x')], desktop)[0]).toContain('--context=arn:aws:eks:eu:1:cluster/x')
    expect(restartCommands([deploy('api', 'web', 'my ctx')], desktop)[0]).toContain("'--context=my ctx'")
  })

  it('gives one command per cluster and namespace, in first-seen order', () => {
    expect(scaleCommands([deploy('a'), deploy('b', 'jobs'), deploy('c'), deploy('d', 'web', 'other')], 3, none)).toEqual([
      'kubectl scale deployments.apps/a deployments.apps/c --replicas=3 -n web',
      'kubectl scale deployments.apps/b --replicas=3 -n jobs',
      'kubectl scale deployments.apps/d --replicas=3 -n web',
    ])
  })

  it('builds set image and set env with quoted values', () => {
    expect(setImageCommand(deploy('api'), 'web', 'nginx:1.27', none)).toBe('kubectl set image deployments.apps/api web=nginx:1.27 -n web')
    expect(setEnvCommand(deploy('api'), 'web', [{ name: 'GREETING', value: 'hello world' }, { name: 'MODE', value: 'prod' }], ['OLD'], none))
      .toBe("kubectl set env deployments.apps/api -c web 'GREETING=hello world' MODE=prod OLD- -n web")
  })

  it('builds a merge patch with the JSON single-quoted', () => {
    expect(mergePatchCommand(deploy('api'), { spec: { note: "it's" } }, desktop))
      .toBe(`kubectl --context=kind-dev patch deployments.apps/api --type merge -p '{"spec":{"note":"it'"'"'s"}}' -n web`)
  })

  it('builds labels with removals and --overwrite, and delete with or without force', () => {
    const pod = { clusterId: 'c', kind: 'pods', name: 'p-1', namespace: 'web' }
    expect(labelCommands([pod], { tier: 'front end' }, ['old'], none)).toEqual(["kubectl label pods/p-1 'tier=front end' old- --overwrite -n web"])
    // The app's grace period, not the pod's own.
    expect(deleteCommands([pod], false, none)).toEqual(['kubectl delete pods/p-1 --grace-period=30 -n web'])
    expect(deleteCommands([pod], true, none)).toEqual(['kubectl delete pods/p-1 --grace-period=0 --force -n web'])
  })

  it('names nodes plainly', () => {
    const node = (name: string) => ({ clusterId: 'c', kind: 'nodes', name })
    expect(cordonCommands([node('n1'), node('n2')], false, none)).toEqual(['kubectl cordon n1 n2'])
    expect(cordonCommands([node('n1')], true, none)).toEqual(['kubectl uncordon n1'])
  })

  it('patches CronJobs to suspend or resume and creates one Job per trigger', () => {
    const cron = (name: string) => ({ clusterId: 'c', kind: 'batch.cronjobs', name, namespace: 'ops' })
    // With the mark that tells a CronJob suspended here from one its owner suspended
    expect(cronJobSuspendCommands([cron('nightly'), cron('hourly')], true, none)).toEqual([
      `kubectl patch cronjobs.batch/nightly cronjobs.batch/hourly --type=merge ` +
        `-p '{"metadata":{"annotations":{"vortilis.com/suspended":"true"}},"spec":{"suspend":true}}' -n ops`,
    ])
    expect(cronJobSuspendCommands([cron('nightly')], false, none)[0]).toContain(
      `'{"metadata":{"annotations":{"vortilis.com/suspended":null,"vortilis.com/suspended-at":null}},"spec":{"suspend":false}}'`)
    expect(triggerCronJobCommands([cron('nightly'), cron('hourly')], none)).toEqual([
      'kubectl create job nightly-manual --from=cronjobs.batch/nightly -n ops',
      'kubectl create job hourly-manual --from=cronjobs.batch/hourly -n ops',
    ])
  })

  it('approximates workload Suspend: scale to 0, a DaemonSet patched off every node', () => {
    const workload = (kind: string, name: string) => ({ clusterId: 'c', kind, name, namespace: 'web' })
    expect(workloadSuspendCommands(
      [workload('apps.deployments', 'api'), workload('apps.daemonsets', 'collector'), workload('apps.statefulsets', 'db')],
      none,
    )).toEqual([
      'kubectl scale deployments.apps/api statefulsets.apps/db --replicas=0 -n web',
      `kubectl patch daemonsets.apps/collector -p '{"spec":{"template":{"spec":{"nodeSelector":{"vortilis.com/suspended":"never-match"}}}}}' -n web`,
    ])
  })

  it('forwards a local port and reads the keyboard refs of custom dialogs', () => {
    expect(portForwardCommand({ clusterId: 'c', kind: 'services', name: 'db', namespace: 'data' }, 15432, 5432, none))
      .toBe('kubectl port-forward services/db 15432:5432 -n data')
    expect(kubectlTargetOf({ clusterId: 'c', name: 'api', namespace: 'web', resourceType: 'apps.deployments' }))
      .toEqual({ clusterId: 'c', kind: 'apps.deployments', name: 'api', namespace: 'web' })
  })
})
