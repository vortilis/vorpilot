/**
 * clusterProvider.test.ts — provider detection by exec command, host, context
 * name, CA and version; the providers' context names parsed; exec arguments
 * read in both flag forms, a masked value never returned.
 */
import { describe, expect, it } from 'vitest'
import {
  argValue, detectProvider, execBase, hasArg, isOidcLogin, localClusterName,
  parseDoksContext, parseEksContext, parseGkeContext,
} from '../lib/clusterProvider'

describe('detectProvider', () => {
  it.each([
    [{ context: 'x', execCommand: '/usr/local/bin/gke-gcloud-auth-plugin' }, 'gke'],
    [{ context: 'x', execCommand: 'aws', execArgs: ['eks', 'get-token'] }, 'eks'],
    [{ context: 'x', execCommand: 'C:\\bin\\aws-iam-authenticator.exe' }, 'eks'],
    [{ context: 'x', execCommand: 'kubelogin', execArgs: ['get-token', '--login', 'azurecli'] }, 'aks'],
    [{ context: 'x', execCommand: 'kubelogin', execArgs: ['get-token', '--oidc-issuer-url=https://id'] }, 'kubernetes'],
    [{ context: 'x', execCommand: 'doctl' }, 'doks'],
    [{ context: 'x', execCommand: 'oci' }, 'oke'],
    [{ context: 'x', execCommand: 'yc' }, 'yandex'],
    [{ context: 'x', execCommand: 'tsh' }, 'teleport'],
    [{ context: 'x', server: 'https://ABC.gr7.eu-west-1.eks.amazonaws.com' }, 'eks'],
    [{ context: 'x', server: 'https://prod-dns-1a2b.hcp.westeurope.azmk8s.io:443' }, 'aks'],
    [{ context: 'x', server: 'https://gke-abc.europe-west3.gke.goog' }, 'gke'],
    [{ context: 'gke_proj_europe-west3_prod' }, 'gke'],
    [{ context: 'arn:aws-cn:eks:cn-north-1:123456789012:cluster/prod' }, 'eks'],
    [{ context: 'do-ams3-web' }, 'doks'],
    [{ context: 'k3d-dev' }, 'k3d'],
    [{ context: 'kind-kind' }, 'kind'],
    [{ context: 'minikube' }, 'minikube'],
    [{ context: 'profile2', caCommonName: 'minikubeCA' }, 'minikube'],
    [{ context: 'docker-desktop' }, 'docker-desktop'],
    [{ context: 'orbstack' }, 'orbstack'],
    [{ context: 'default/api-cluster-example-com:6443/kube:admin' }, 'openshift'],
    [{ context: 'lab', version: 'v1.31.4+k3s1' }, 'k3s'],
    [{ context: 'lab', version: 'v1.30.5-gke.1014001' }, 'gke'],
    [{ context: 'lab' }, 'kubernetes'],
  ])('%j → %s', (input, id) => {
    expect(detectProvider(input).id).toBe(id)
  })

  it('takes the exec command before the context name', () => {
    expect(detectProvider({ context: 'k3d-x', execCommand: 'gke-gcloud-auth-plugin' }).id).toBe('gke')
  })
})

describe('context names', () => {
  it('parses a GKE context and refuses other shapes', () => {
    expect(parseGkeContext('gke_my-proj_us-central1-a_web')).toEqual({ project: 'my-proj', location: 'us-central1-a', cluster: 'web' })
    expect(parseGkeContext('gke_a_b')).toBeUndefined()
    expect(parseGkeContext('gke__b_c')).toBeUndefined()
  })

  it('parses EKS ARNs of every partition', () => {
    expect(parseEksContext('arn:aws:eks:eu-west-1:111122223333:cluster/prod-1')).toEqual({ partition: 'aws', region: 'eu-west-1', account: '111122223333', cluster: 'prod-1' })
    expect(parseEksContext('arn:aws-us-gov:eks:us-gov-west-1:1:cluster/x')?.partition).toBe('aws-us-gov')
    expect(parseEksContext('arn:aws:iam::1:role/x')).toBeUndefined()
  })

  it('parses DOKS and local names', () => {
    expect(parseDoksContext('do-nyc1-shop')).toEqual({ region: 'nyc1', cluster: 'shop' })
    expect(localClusterName('k3d-dev', 'k3d-')).toBe('dev')
    expect(localClusterName('k3d-', 'k3d-')).toBeUndefined()
  })
})

describe('exec arguments', () => {
  it('reads --flag value and --flag=value', () => {
    expect(argValue(['--cluster-name', 'web', '--region=eu-west-1'], ['--cluster-name'])).toBe('web')
    expect(argValue(['--cluster-name', 'web', '--region=eu-west-1'], ['--region'])).toBe('eu-west-1')
    expect(argValue(['-l', 'azurecli'], ['--login', '-l'])).toBe('azurecli')
  })

  it('never returns a masked, empty or flag-shaped value', () => {
    expect(argValue(['--client-secret', '<hidden>'], ['--client-secret'])).toBeUndefined()
    expect(argValue(['--profile='], ['--profile'])).toBeUndefined()
    expect(argValue(['--profile', '--region', 'x'], ['--profile'])).toBeUndefined()
    expect(argValue(undefined, ['--profile'])).toBeUndefined()
  })

  it('finds a flag alone or with a value', () => {
    expect(hasArg(['--use_application_default_credentials'], '--use_application_default_credentials')).toBe(true)
    expect(hasArg(['--oidc-issuer-url=https://x'], '--oidc-issuer-url')).toBe(true)
    expect(hasArg([], '--x')).toBe(false)
  })

  it('normalises the command name', () => {
    expect(execBase('C:\\Tools\\Kubelogin.EXE')).toBe('kubelogin')
    expect(execBase('/opt/bin/aws')).toBe('aws')
    expect(execBase(undefined)).toBe('')
  })

  it('tells int128 kubelogin from Azure kubelogin', () => {
    expect(isOidcLogin('kubectl', ['oidc-login', 'get-token'])).toBe(true)
    expect(isOidcLogin('kubelogin', ['get-token', '--oidc-issuer-url', 'https://id'])).toBe(true)
    expect(isOidcLogin('kubelogin', ['get-token', '--login', 'devicecode'])).toBe(false)
  })
})
