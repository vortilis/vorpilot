/**
 * clusterErrorClassifier.kubeconfig.test.ts — a cluster whose kubeconfig files
 * broke while Scout runs fails in Scout's fixed frame and is classified as a
 * kubeconfig that does not load, before any pattern its file path could trip;
 * a file the kubeconfig names (a certificate, a token) that cannot be read, and
 * a validation refusal, are not taken for it.
 */
import { describe, expect, it } from 'vitest'
import { classifyClusterError } from '../clusterErrorClassifier'

const loadFrame = 'failed to create client: kubeconfig does not load for context "prod": '
const configFrame = 'failed to create client: failed to create rest config for context "prod": '

describe('classifyClusterError — a kubeconfig that does not load', () => {
  it.each([
    '/home/u/.kube/config: user "dev" is defined more than once in this file',
    '/home/u/.kube/401-x509/config: not valid YAML at line 7',
    '/Users/u/Downloads/k.yaml: the system does not let the app read it (on macOS, see Privacy & Security)',
    '/home/u/.kube/config: cannot be read (too many open files)',
  ])('%s', (described) => {
    const classified = classifyClusterError(loadFrame + described)
    expect(classified.category).toBe('config')
    expect(classified.shortMessage).toBe('Kubeconfig does not load')
  })

  it('does not take an unreadable certificate or token file for it', () => {
    for (const refusal of [
      'invalid configuration: [unable to read client-cert /p/cert.pem for u due to open /p/cert.pem: permission denied]',
      'open /var/run/token: permission denied',
    ]) {
      expect(classifyClusterError(configFrame + refusal).shortMessage).not.toBe('Kubeconfig does not load')
    }
  })

  it('leaves a validation refusal as an invalid kubeconfig', () => {
    const classified = classifyClusterError(configFrame + `invalid configuration: no server found for cluster "c"`)
    expect(classified.shortMessage).toBe('Invalid kubeconfig')
  })
})
