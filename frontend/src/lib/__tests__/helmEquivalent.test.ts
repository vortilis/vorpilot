/**
 * helmEquivalent.test.ts — the helm commands of the Helm release dialogs:
 * rollback with --wait, uninstall with or without --keep-history, install with
 * the values file only for overrides, the mapping plugin, the context on
 * Desktop only, and quoting.
 */
import { describe, expect, it } from 'vitest'
import { contextOfPlatform } from '../kubectlEquivalent'
import {
  helmChartRef, helmInstallCommand, helmMapAPIsCommands, helmRepoAddCommand, helmRollbackCommand, helmUninstallCommand, helmUpgradeValuesCommand,
} from '../helmEquivalent'

const target = { clusterId: 'kind-dev', namespace: 'apps', name: 'web' }

describe('helmEquivalent', () => {
  it('rolls back, with the context on Desktop only', () => {
    expect(helmRollbackCommand(target, 3, contextOfPlatform(false))).toBe('helm rollback web 3 -n apps --wait')
    expect(helmRollbackCommand(target, 3, contextOfPlatform(true))).toBe('helm rollback web 3 -n apps --kube-context kind-dev --wait')
  })

  it('uninstalls, keeping the history when asked', () => {
    expect(helmUninstallCommand(target, false, contextOfPlatform(false))).toBe('helm uninstall web -n apps')
    expect(helmUninstallCommand(target, true, contextOfPlatform(false))).toBe('helm uninstall web -n apps --keep-history')
  })

  it('upgrades with the values file, replacing the previous values', () => {
    expect(helmUpgradeValuesCommand(target, 'nginx', '1.2.3', contextOfPlatform(false)))
      .toBe('helm upgrade web nginx --version 1.2.3 -n apps -f values.yaml --reset-values --wait')
  })

  it('names the chart in its source for a chart upgrade', () => {
    const http = { name: 'jetstack', kind: 'http', url: 'https://charts.jetstack.io' }
    const oci = { name: 'bitnami', kind: 'oci', url: 'oci://registry-1.docker.io/bitnamicharts/' }
    expect(helmUpgradeValuesCommand(target, helmChartRef(http, 'cert-manager'), 'v1.21.3', contextOfPlatform(false), 300))
      .toBe('helm upgrade web jetstack/cert-manager --version v1.21.3 -n apps -f values.yaml --reset-values --wait --timeout 300s')
    expect(helmChartRef(oci, 'redis')).toBe('oci://registry-1.docker.io/bitnamicharts/redis')
    expect(helmRepoAddCommand(http)).toBe('helm repo add jetstack https://charts.jetstack.io')
    expect(helmRepoAddCommand(oci)).toBe('')
  })

  it('installs, with the values file only when something is overridden', () => {
    expect(helmInstallCommand(target, 'jetstack/cert-manager', 'v1.21.3', { createNamespace: true, overrides: true }, contextOfPlatform(false), 300))
      .toBe('helm install web jetstack/cert-manager --version v1.21.3 -n apps --create-namespace -f values.yaml --wait --timeout 300s')
    expect(helmInstallCommand(target, 'nginx', '1.0.0', { createNamespace: false, overrides: false }, contextOfPlatform(false)))
      .toBe('helm install web nginx --version 1.0.0 -n apps --wait')
  })

  it('maps removed APIs with the plugin, installed first', () => {
    expect(helmMapAPIsCommands(target, contextOfPlatform(false))).toEqual([
      'helm plugin install https://github.com/helm/helm-mapkubeapis  # Helm 4: add --verify=false (the plugin is not signed)',
      'helm mapkubeapis web --namespace apps',
    ])
    expect(helmMapAPIsCommands(target, contextOfPlatform(true))[1]).toBe('helm mapkubeapis web --namespace apps --kube-context kind-dev')
  })

  it('quotes a context that needs it', () => {
    const odd = { ...target, clusterId: "my ctx's" }
    expect(helmUninstallCommand(odd, false, contextOfPlatform(true))).toBe(`helm uninstall web -n apps --kube-context 'my ctx'"'"'s'`)
  })
})
