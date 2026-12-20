/**
 * clusterFixes.test.ts — the cluster page's state matrix: every row of the
 * plan gets its title, cause and steps; the kubeconfig decides before an
 * error text; commands carry the context's own values, quoted, and the app's
 * KUBECONFIG; a masked argument never reaches a command.
 */
import { describe, expect, it } from 'vitest'
import type { backend } from '../../../../wailsjs/go/models'
import type { ClusterInfo } from '@/services/adapters/types'
import { detectProvider } from '../lib/clusterProvider'
import { diagnoseCluster, kubeconfigWarnings, signInKind, type DiagnoseInput } from '../lib/clusterFixes'
import type { ContextKubeconfig } from '../lib/kubeconfigContexts'

const NOW = Date.parse('2026-12-05T12:00:00Z')

function cluster(fields: Partial<ClusterInfo> = {}): ClusterInfo {
  return { name: 'c', context: 'c', server: 'https://c.example.com', status: 'CLUSTER_STATUS_UNHEALTHY', provider: 'CLUSTER_PROVIDER_DIRECT', ...fields }
}

function exec(command: string, args: string[], fields: Partial<backend.KubeconfigViewExec> = {}): backend.KubeconfigViewExec {
  return { command, args, apiVersion: 'client.authentication.k8s.io/v1', hiddenArgs: 0, env: [], installHint: '', path: `/usr/bin/${command}`, interaction: 'silent', ...fields } as backend.KubeconfigViewExec
}

function kube(name: string, user: Partial<backend.KubeconfigViewUser>, clusterFields: Partial<backend.KubeconfigViewCluster> = {}): ContextKubeconfig {
  return {
    context: { id: `context:1:${name}`, name, file: '/k', shadowedBy: '', cluster: name, user: name, namespace: '', clusterId: 'c1', userId: 'u1', current: false } as backend.KubeconfigViewContext,
    cluster: { id: 'c1', name, file: '/k', shadowedBy: '', server: 'https://c.example.com', proxyUrl: '', tls: 'ca-data', caFile: '', tlsServerName: '', used: true, ...clusterFields } as backend.KubeconfigViewCluster,
    user: { id: 'u1', name: 'me', file: '/k', shadowedBy: '', auth: 'exec', certificateFile: '', keyFile: '', tokenFile: '', username: '', actsAs: '', actsAsUid: '', actsAsGroups: [], actsAsExtraKeys: [], used: true, ...user } as backend.KubeconfigViewUser,
    problems: [],
  }
}

function input(c: ClusterInfo, k?: ContextKubeconfig, fields: Partial<DiagnoseInput> = {}): DiagnoseInput {
  return {
    cluster: c, probing: false, kube: k,
    provider: detectProvider({ context: c.context, server: c.server, execCommand: k?.user?.exec?.command, execArgs: k?.user?.exec?.args }),
    command: { shell: 'posix', kubeconfig: '' }, platform: 'linux', firstKubeconfigFile: '', now: NOW, ...fields,
  }
}

const commands = (p: ReturnType<typeof diagnoseCluster>) => p?.steps.map(s => s.command?.text).filter(Boolean) ?? []

describe('diagnoseCluster — states', () => {
  it('has nothing to say for a serving cluster', () => {
    expect(diagnoseCluster(input(cluster({ status: 'CLUSTER_STATUS_HEALTHY' })))).toBeNull()
    expect(diagnoseCluster(input(cluster({ status: 'CLUSTER_STATUS_DEGRADED' })))).toBeNull()
  })

  it('says Connecting while a probe runs, whatever the status', () => {
    const k = kube('c', { exec: exec('kubelogin', ['get-token', '--oidc-issuer-url=https://id'], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ status: 'CLUSTER_STATUS_UNHEALTHY' }), k, { probing: true }))
    expect(p?.kind).toBe('connecting')
    expect(p?.cause).toMatch(/browser/)
    expect(p?.signIn).toBe(true)
  })

  it('says Checking for UNKNOWN', () => {
    expect(diagnoseCluster(input(cluster({ status: 'CLUSTER_STATUS_UNKNOWN' })))?.kind).toBe('checking')
  })

  it('asks to sign in for UNVERIFIED, with the terminal step', () => {
    const k = kube('c', { exec: exec('tsh', ['kube', 'credentials', '--proxy=tp.example.com:443'], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ status: 'CLUSTER_STATUS_UNVERIFIED' }), k))
    expect(p?.kind).toBe('sign-in-needed')
    expect(p?.signIn).toBe(true)
    expect(p?.cause).toContain('tsh')
    expect(commands(p)).toEqual(['tsh login --proxy tp.example.com:443', 'kubectl --context c get --raw /version'])
  })

  it('reads an UNHEALTHY cluster without a message as no answer, with the proxy', () => {
    const k = kube('c', { auth: 'token' }, { proxyUrl: 'http://proxy:3128' })
    const p = diagnoseCluster(input(cluster({ errorMessage: '' }), k))
    expect(p?.kind).toBe('no-answer')
    expect(p?.steps.some(s => s.text?.includes('http://proxy:3128'))).toBe(true)
  })

  it('points to the Local Network permission on macOS for no route to host', () => {
    const p = diagnoseCluster(input(cluster({ errorMessage: 'dial tcp 192.168.1.5:6443: connect: no route to host' }), undefined, { platform: 'mac' }))
    expect(p?.steps.some(s => /local network/i.test(s.label) && s.text?.includes('Privacy & Security'))).toBe(true)
    // Elsewhere the step is not offered.
    const linux = diagnoseCluster(input(cluster({ errorMessage: 'connect: no route to host' })))
    expect(linux?.steps.some(s => /local network/i.test(s.label))).toBe(false)
  })
})

describe('diagnoseCluster — NEEDS_AUTH', () => {
  it('for a silent plugin: provider sign-in, terminal, and the identity hint', () => {
    const k = kube('arn:aws:eks:eu-west-1:111122223333:cluster/prod', {
      exec: exec('aws', ['--region', 'eu-west-1', 'eks', 'get-token', '--cluster-name', 'prod', '--profile', 'dev']),
    })
    const p = diagnoseCluster(input(cluster({ context: 'arn:aws:eks:eu-west-1:111122223333:cluster/prod', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH', errorMessage: 'sign-in expired — reconnect to re-authenticate' }), k))
    expect(p?.kind).toBe('sign-in-expired')
    expect(p?.signIn).toBe(false)
    expect(commands(p)).toEqual([
      'aws sso login --profile dev',
      'aws eks update-kubeconfig --name prod --region eu-west-1 --profile dev',
      'kubectl --context arn:aws:eks:eu-west-1:111122223333:cluster/prod get --raw /version',
    ])
    expect(p?.steps[p.steps.length - 1].label).toMatch(/identity/)
  })

  it('for an asking plugin: Sign in, with one terminal step', () => {
    const k = kube('c', { exec: exec('kubectl', ['oidc-login', 'get-token', '--oidc-issuer-url=https://id'], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), k))
    expect(p?.signIn).toBe(true)
    expect(p?.steps.filter(s => s.label === 'Sign in from a terminal')).toHaveLength(1)
    expect(p?.steps[0].text).toMatch(/device-code/)
  })
})

describe('diagnoseCluster: sign-in through the cloud CLI', () => {
  const eks = (cloud: string) => kube('prod', { exec: exec('aws', ['eks', 'get-token', '--cluster-name', 'prod'], { cloudSignIn: cloud }) })

  const browser = { cloudSignInKind: 'browser' }

  it('is offered when the sign-in is what is wrong and the identity signs in in the browser', () => {
    expect(diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), eks('aws'), browser))?.cloudSignIn).toBe(true)
    const expired = diagnoseCluster(input(cluster({ errorMessage: 'Error loading SSO Token: Token for dev does not exist. Run aws sso login' }), eks('aws'), browser))
    expect(expired?.kind).toBe('failed')
    expect(expired?.cloudSignIn).toBe(true)
    const gke = kube('gke', { exec: exec('gke-gcloud-auth-plugin', [], { cloudSignIn: 'gcp' }) })
    expect(diagnoseCluster(input(cluster({ errorMessage: 'Reauthentication failed. cannot prompt during non-interactive execution.' }), gke, browser))?.cloudSignIn).toBe(true)
    // Not before the kind is known.
    expect(diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), eks('aws')))?.cloudSignIn).toBeFalsy()
  })

  const keyed = kube('prod', { exec: exec('aws', ['eks', 'get-token', '--cluster-name', 'prod', '--profile', 'ua'], { cloudSignIn: 'aws' }) })

  it('for a profile with keys whose session is not known to hold: its keys checked, no SSO sign-in', () => {
    const p = diagnoseCluster(input(cluster({ context: 'prod', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), keyed, { cloudSignInKind: 'keys', cloudSession: 'unknown' }))
    expect(p?.cloudSignIn).toBeFalsy()
    expect(p?.refused).toBeFalsy()
    expect(p?.cause).toMatch(/access keys or role/)
    expect(commands(p)[0]).toBe('aws sts get-caller-identity --profile ua')
    expect(commands(p).some(c => c?.includes('sso login'))).toBe(false)
  })

  it('when the session holds, the cluster refuses the identity: said so, its mapping suspected, no sign-in', () => {
    for (const fields of [{ ...browser, cloudSession: 'valid' }, { cloudSignInKind: 'keys', cloudSession: 'valid' }]) {
      const p = diagnoseCluster(input(cluster({ context: 'prod', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), keyed, fields))
      expect(p?.refused).toBe(true)
      expect(p?.cloudSignIn).toBe(false)
      expect(p?.title).toBe('Access refused for prod')
      expect(p?.cause).toMatch(/Signed in to AWS, but the cluster does not let this identity in\. Most likely its aws-auth ConfigMap/)
      expect(p?.steps.map(s => s.label)).toEqual(['Check that your identity may use the cluster', 'Find the identity to give the administrator'])
      expect(commands(p)).toEqual(['aws sts get-caller-identity --profile ua'])
    }
    const gke = kube('gke', { exec: exec('gke-gcloud-auth-plugin', [], { cloudSignIn: 'gcp' }) })
    const p = diagnoseCluster(input(cluster({ context: 'gke_p_europe-west3_web', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), gke, { ...browser, cloudSession: 'valid' }))
    expect(p?.cause).toMatch(/Signed in to Google Cloud.*IAM role/)
  })

  it('when the cluster sees a role, gives the aws-auth entry for mapRoles and the check of who it sees', () => {
    const sso = kube('stg', { exec: exec('aws', ['--region', 'us-east-1', 'eks', 'get-token', '--cluster-name', 'stg', '--profile', 'admin'], { cloudSignIn: 'aws' }) })
    const role = 'arn:aws:iam::210987654321:role/AWSReservedSSO_AdministratorAccess_0123456789abcdef'
    const p = diagnoseCluster(input(cluster({ context: 'stg', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), sso, {
      ...browser, cloudSession: 'valid', cloudPrincipal: { name: role, kind: 'role' },
    }))
    expect(p?.steps[1].label).toBe('Give the administrator this aws-auth entry, for mapRoles')
    expect(p?.steps[1].command?.text).toBe(`- rolearn: ${role}\n  username: {{SessionName}}\n  groups:\n    - <group>`)
    expect(p?.steps[1].text).toMatch(/under mapRoles: under mapUsers it is ignored/)
    expect(commands(p)[1]).toBe('kubectl --context stg auth whoami')
    // A user goes to mapUsers, as userarn.
    const user = diagnoseCluster(input(cluster({ context: 'stg', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), sso, {
      cloudSignInKind: 'keys', cloudSession: 'valid', cloudPrincipal: { name: 'arn:aws:iam::210987654321:user/deploy', kind: 'user' },
    }))
    expect(user?.steps[1].command?.text).toMatch(/^- userarn: arn:aws:iam::210987654321:user\/deploy\n {2}username: deploy\n/)
    // Not read: how to find it, in the entry's region.
    const unread = diagnoseCluster(input(cluster({ context: 'stg', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), sso, { ...browser, cloudSession: 'valid' }))
    expect(commands(unread)).toEqual(['aws sts get-caller-identity --profile admin --region us-east-1'])
  })

  it('when the session ended, the sign-in is offered', () => {
    const p = diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), eks('aws'), { ...browser, cloudSession: 'expired' }))
    expect([p?.cloudSignIn, p?.refused]).toEqual([true, undefined])
  })

  it('for a Google service account: its key, not a browser sign-in', () => {
    const k = kube('gke', { exec: exec('gke-gcloud-auth-plugin', [], { cloudSignIn: 'gcp' }) })
    const p = diagnoseCluster(input(cluster({ errorMessage: 'Reauthentication failed.' }), k, { cloudSignInKind: 'service' }))
    expect(p?.cloudSignIn).toBeFalsy()
    expect(commands(p)[0]).toBe('gcloud auth activate-service-account --key-file <key-file>')
  })

  it('is not offered for another problem, or a plugin no cloud CLI signs in', () => {
    expect(diagnoseCluster(input(cluster({ errorMessage: 'dial tcp 10.0.0.1:443: i/o timeout' }), eks('aws')))?.cloudSignIn).toBeFalsy()
    // A role that may not sign in stays so after a sign-in.
    const denied = diagnoseCluster(input(cluster({ errorMessage: 'An error occurred (AccessDenied) when calling the AssumeRole operation: not authorized to perform sts:AssumeRole' }), eks('aws')))
    expect(denied?.classified?.id).toBe('aws-sts-denied')
    expect(denied?.cloudSignIn).toBeFalsy()
    expect(diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), eks('')))?.cloudSignIn).toBeFalsy()
    expect(diagnoseCluster(input(cluster({ reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' })))?.cloudSignIn).toBeFalsy()
  })
})

describe('diagnoseCluster — the kubeconfig decides first', () => {
  it('a plugin that is not installed', () => {
    const k = kube('gke_p_europe-west3_web', { exec: exec('gke-gcloud-auth-plugin', [], { path: '' }) })
    const p = diagnoseCluster(input(cluster({ context: 'gke_p_europe-west3_web', errorMessage: 'connection refused' }), k))
    expect(p?.cause).toMatch(/not installed/)
    expect(commands(p)).toEqual(['gcloud components install gke-gcloud-auth-plugin'])
  })

  it('an expired client certificate of a k3d cluster', () => {
    const k = kube('k3d-dev', { auth: 'client-certificate', certificate: { commonName: 'system:admin', organizations: [], issuer: 'k3s-client-ca', notAfter: '2026-11-01T00:00:00Z', count: 1 } as backend.KubeconfigViewCertificate })
    const p = diagnoseCluster(input(cluster({ context: 'k3d-dev', errorMessage: 'x509: certificate has expired' }), k))
    expect(p?.cause).toContain('2026-11-01')
    expect(commands(p)).toEqual(['k3d cluster stop dev', 'k3d cluster start dev', 'k3d kubeconfig merge dev --kubeconfig-merge-default'])
  })

  it('an expired static token of an OpenShift context', () => {
    const k = kube('default/api-ocp-example-com:6443/me', { auth: 'token', token: { jwt: true, issuer: '', subject: 'me', expires: '2026-12-01T00:00:00Z' } as backend.KubeconfigViewToken }, { server: 'https://api.ocp.example.com:6443' })
    const p = diagnoseCluster(input(cluster({ context: 'default/api-ocp-example-com:6443/me', errorMessage: 'Unauthorized' }), k))
    expect(p?.cause).toMatch(/token/)
    expect(commands(p)).toEqual(['oc login --server https://api.ocp.example.com:6443'])
  })
})

describe('diagnoseCluster — classified errors', () => {
  it('GKE: gcloud sign-in, then get-credentials from the context name, with the app KUBECONFIG', () => {
    const k = kube('gke_my-proj_europe-west3_web', { exec: exec('gke-gcloud-auth-plugin', []) })
    const p = diagnoseCluster(input(
      cluster({ context: 'gke_my-proj_europe-west3_web', errorMessage: 'Reauthentication failed. cannot prompt during non-interactive execution.' }), k,
      { command: { shell: 'posix', kubeconfig: '/a:/b' } },
    ))
    expect(p?.classified?.id).toBe('gcloud-reauth')
    expect(commands(p)).toEqual([
      'gcloud auth login',
      'rm -f ~/.kube/gke_gcloud_auth_plugin_cache',
      "KUBECONFIG=/a:/b gcloud container clusters get-credentials web --location europe-west3 --project my-proj",
    ])
  })

  it('GKE sign-in rejected: clearing the plugin token cache, in PowerShell on Windows', () => {
    const k = kube('gke_p_europe-west3_web', { exec: exec('gke-gcloud-auth-plugin', []) })
    const p = diagnoseCluster(input(
      cluster({ context: 'gke_p_europe-west3_web', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), k,
      { command: { shell: 'powershell', kubeconfig: '' }, platform: 'windows' },
    ))
    const step = p?.steps.find(s => /token cache/.test(s.label))
    expect(step?.command?.text).toBe('Remove-Item -ErrorAction SilentlyContinue $HOME\\.kube\\gke_gcloud_auth_plugin_cache')
    expect(p?.steps.indexOf(step!)).toBe(1) // right after the sign-in
  })

  it('a plugin that exited with an error: the provider sign-in, then the terminal to see its message', () => {
    const k = kube('gke_p_europe-west3_web', { exec: exec('gke-gcloud-auth-plugin', []) })
    const p = diagnoseCluster(input(cluster({ context: 'gke_p_europe-west3_web', errorMessage: 'failed to create client: exec: executable gke-gcloud-auth-plugin failed with exit code 1' }), k))
    expect(p?.cause).toBe('The sign-in program failed.')
    expect(commands(p)).toEqual([
      'gcloud auth login',
      'rm -f ~/.kube/gke_gcloud_auth_plugin_cache',
      'gcloud container clusters get-credentials web --location europe-west3 --project p',
      'kubectl --context gke_p_europe-west3_web get --raw /version',
    ])
  })

  it('GKE with application default credentials', () => {
    const k = kube('gke_p_l_c', { exec: exec('gke-gcloud-auth-plugin', ['--use_application_default_credentials']) })
    const p = diagnoseCluster(input(cluster({ context: 'gke_p_l_c', errorMessage: 'problem refreshing your current auth tokens' }), k))
    expect(commands(p)[0]).toBe('gcloud auth application-default login')
  })

  it('AWS SSO with AWS_PROFILE in the env: a profile placeholder', () => {
    const k = kube('arn:aws:eks:us-east-1:1:cluster/api', { exec: exec('aws', ['eks', 'get-token', '--cluster-name', 'api'], { env: ['AWS_PROFILE'] }) })
    const p = diagnoseCluster(input(cluster({ context: 'arn:aws:eks:us-east-1:1:cluster/api', errorMessage: 'Error when retrieving token from sso: Token has expired and refresh failed' }), k))
    expect(p?.classified?.id).toBe('aws-sso-expired')
    expect(p?.steps[0].command).toEqual({ text: 'aws sso login --profile <profile>', placeholders: ['profile'] })
  })

  it('AKS azurecli: az login, then get-credentials with a resource group placeholder and --file', () => {
    const k = kube('prod-aks', { exec: exec('kubelogin', ['get-token', '--login', 'azurecli', '--server-id', '6dae42f8']) })
    const p = diagnoseCluster(input(cluster({ context: 'prod-aks', errorMessage: 'AADSTS70043: The refresh token has expired' }), k, { firstKubeconfigFile: '/home/u/.kube/work' }))
    expect(commands(p)).toEqual(['az login', 'az aks get-credentials --name prod-aks --resource-group <resource-group> --file /home/u/.kube/work'])
  })

  it('AKS devicecode: the terminal step (the code is printed there)', () => {
    const k = kube('aks1', { exec: exec('kubelogin', ['get-token', '-l', 'devicecode'], { interaction: 'interactive' }) })
    const p = diagnoseCluster(input(cluster({ context: 'aks1', status: 'CLUSTER_STATUS_UNVERIFIED' }), k))
    expect(commands(p)[0]).toBe('kubectl --context aks1 get --raw /version')
  })

  it('DOKS: the cluster id from the exec arguments', () => {
    const k = kube('do-ams3-web', { exec: exec('doctl', ['kubernetes', 'cluster', 'kubeconfig', 'exec-credential', '--version=v1beta1', '--context=default', 'c0ffee-id']) })
    const p = diagnoseCluster(input(cluster({ context: 'do-ams3-web', errorMessage: 'doctl: access token is required' }), k))
    expect(commands(p)).toEqual(['doctl auth init', 'doctl kubernetes cluster kubeconfig save c0ffee-id'])
  })

  it('a static user rejected (401): issue a new token', () => {
    const k = kube('lab', { auth: 'token' })
    const p = diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'the server has asked for the client to provide credentials (Unauthorized)' }), k))
    expect(p?.steps[0].label).toBe('Get a new token')
  })

  it('a forbidden check names the user', () => {
    const k = kube('lab', { auth: 'client-certificate', certificate: { commonName: 'alice', organizations: [], issuer: '', notAfter: '2030-01-01T00:00:00Z', count: 1 } as backend.KubeconfigViewCertificate })
    const p = diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'version is forbidden: User "alice" cannot get path "/version"' }), k))
    expect(p?.steps[0].text).toContain('"alice"')
  })

  it('a kubeconfig problem links to the Kubeconfig page', () => {
    const p = diagnoseCluster(input(cluster({ errorMessage: 'failed to create client: kubeconfig does not load for context "c": /k: not valid YAML' })))
    expect(p?.steps[0].link?.to).toBe('/kubeconfig')
  })

  it('an unknown error keeps the full text for the raw block', () => {
    const p = diagnoseCluster(input(cluster({ errorMessage: 'something odd happened' })))
    expect(p?.classified?.id).toBe('unknown')
    expect(p?.cause).toMatch(/full error/)
  })

  it('a masked argument never reaches a command', () => {
    const k = kube('lab', { exec: exec('kubectl', ['oidc-login', 'get-token', '--oidc-client-secret', '<hidden>'], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ context: 'lab', status: 'CLUSTER_STATUS_UNVERIFIED' }), k))
    expect(commands(p).join('\n')).not.toContain('<hidden>')
  })
})

describe('diagnoseCluster — steps belong to the cluster\'s provider', () => {
  it('an Azure OAuth answer with invalid_grant gives az login, not gcloud', () => {
    const k = kube('aks1', { exec: exec('kubelogin', ['get-token', '--login', 'azurecli']) })
    const p = diagnoseCluster(input(cluster({ context: 'aks1', errorMessage: 'AADSTS50173: The provided grant has expired. {"error":"invalid_grant"}' }), k))
    expect(commands(p).some(c => c?.startsWith('gcloud'))).toBe(false)
    expect(commands(p)[0]).toBe('az login')
  })

  it('an OIDC invalid_grant gives the OIDC steps, never Google ones', () => {
    const k = kube('lab', { exec: exec('kubectl', ['oidc-login', 'get-token', '--oidc-issuer-url=https://id'], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'oauth2: "invalid_grant" "Token is not active"' }), k))
    expect(commands(p).join('\n')).not.toContain('gcloud')
    expect(commands(p)).toContain('kubectl --context lab get --raw /version')
  })

  it('a generic "not logged in" on a non-Teleport cluster gives no tsh step', () => {
    const k = kube('lab', { exec: exec('vault-k8s-login', [], { interaction: 'unknown' }) })
    const p = diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'error: not logged in' }), k))
    expect(commands(p).join('\n')).not.toContain('tsh')
  })

  it('OKE with the masked --auth value shows the session steps', () => {
    const k = kube('oke1', { exec: exec('oci', ['ce', 'cluster', 'generate-token', '--cluster-id', 'ocid1.cluster.x', '--auth', '<hidden>', '--profile', 'work']) })
    const p = diagnoseCluster(input(cluster({ context: 'oke1', errorMessage: 'connection refused' }), k, { now: NOW }))
    const session = diagnoseCluster(input(cluster({ context: 'oke1', status: 'CLUSTER_STATUS_UNVERIFIED' }), k))
    expect(commands(session).slice(0, 2)).toEqual(['oci session refresh --profile work', 'oci session authenticate --profile work'])
    expect(p?.classified?.id).toBe('net-refused')
  })

  it('an expired server certificate on a cloud cluster is the administrator\'s, on k3d a restart', () => {
    const gke = kube('gke_p_l_c', { exec: exec('gke-gcloud-auth-plugin', []) })
    const p = diagnoseCluster(input(cluster({ context: 'gke_p_l_c', errorMessage: 'x509: certificate has expired or is not yet valid: current time 2026-12-05 is after 2026-11-01' }), gke))
    expect(p?.steps[0].label).toMatch(/API server's certificate/)
    const k3d = kube('k3d-dev', { auth: 'client-certificate' })
    const q = diagnoseCluster(input(cluster({ context: 'k3d-dev', errorMessage: 'x509: certificate has expired or is not yet valid: current time 2026-12-05 is after 2026-11-01' }), k3d, { firstKubeconfigFile: '/home/u/.kube/k3d' }))
    expect(commands(q)).toEqual(['k3d cluster stop dev', 'k3d cluster start dev', 'k3d kubeconfig merge dev --output /home/u/.kube/k3d'])
  })

  it('static credentials by kind: token file, basic auth', () => {
    const file = kube('lab', { auth: 'token-file', tokenFile: '/var/run/token' })
    expect(diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'Unauthorized' }), file))?.steps[0].text).toContain('/var/run/token')
    const basic = kube('lab', { auth: 'basic', username: 'admin' })
    expect(diagnoseCluster(input(cluster({ context: 'lab', errorMessage: 'Unauthorized' }), basic))?.steps[0].text).toMatch(/basic authentication/)
  })

  it('an oidc auth-provider whose sign-in expired: get a new kubeconfig', () => {
    const k = kube('lab', { auth: 'auth-provider', authProvider: { name: 'oidc', configKeys: [] } as backend.KubeconfigViewAuthProvider })
    const p = diagnoseCluster(input(cluster({ context: 'lab', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }), k))
    expect(p?.signIn).toBe(true)
    expect(p?.steps[0].label).toBe('Get a new kubeconfig')
  })

  it('a name that does not resolve says the cluster may be gone', () => {
    const p = diagnoseCluster(input(cluster({ errorMessage: 'dial tcp: lookup api.gone.example: no such host' })))
    expect(p?.steps[0].text).toMatch(/deleted/)
  })

  it('a context that reads as an option becomes a placeholder in an argument\'s place', () => {
    const k = kube('k3d---all', { auth: 'client-certificate', certificate: { commonName: 'a', organizations: [], issuer: '', notAfter: '2026-01-01T00:00:00Z', count: 1 } as backend.KubeconfigViewCertificate })
    const p = diagnoseCluster(input(cluster({ context: 'k3d---all', errorMessage: '' }), k))
    expect(commands(p)[0]).toBe('k3d cluster stop <cluster>')
  })
})

describe('signInKind and warnings', () => {
  it('classifies the user', () => {
    expect(signInKind(undefined)).toBe('unknown')
    expect(signInKind(kube('c', { auth: 'token' }))).toBe('static')
    expect(signInKind(kube('c', { auth: 'auth-provider' }))).toBe('auth-provider')
    expect(signInKind(kube('c', { exec: exec('x', [], { interaction: 'interactive' }) }))).toBe('interactive')
  })

  it('warns ahead of an expiry and for a missing plugin', () => {
    const k = kube('c', {
      exec: exec('kubelogin', [], { path: '' }),
      certificate: { commonName: 'a', organizations: [], issuer: '', notAfter: '2026-12-10T00:00:00Z', count: 1 } as backend.KubeconfigViewCertificate,
    }, { ca: { commonName: 'ca', organizations: [], issuer: '', notAfter: '2026-01-01T00:00:00Z', count: 1 } as backend.KubeconfigViewCertificate })
    expect(kubeconfigWarnings(k, NOW)).toEqual([
      'Sign-in program "kubelogin" not found',
      'Client certificate expires on 2026-12-10',
      'CA certificate expired on 2026-01-01',
    ])
    expect(kubeconfigWarnings(undefined, NOW)).toEqual([])
  })
})
