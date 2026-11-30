/**
 * parseContainerStatus.test.ts — Unit tests for pure container status parsing.
 *
 * Tests parseAllContainerStatuses and related helpers extracted from
 * useDetailPodContainers.ts into utils/parseContainerStatus.ts.
 */
import { describe, test, expect } from 'vitest'
import { parseAllContainerStatuses, parseProbes } from '@/utils/parseContainerStatus'

// =============================================================================
// Test helpers
// =============================================================================

function makePodObj(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: { name: 'test-pod', namespace: 'default' },
    spec: { containers: [] },
    status: {},
    ...overrides,
  }
}

function makeContainerStatus(overrides: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    name: 'app',
    image: 'nginx:latest',
    ready: true,
    restartCount: 0,
    state: { running: { startedAt: '2024-01-01T00:00:00Z' } },
    ...overrides,
  }
}

// =============================================================================
// Tests
// =============================================================================

describe('parseAllContainerStatuses', () => {
  test('returns [] for pod with no status', () => {
    const obj = makePodObj({ status: undefined })
    expect(parseAllContainerStatuses(obj)).toEqual([])
  })

  test('returns [] for pod with empty status', () => {
    const obj = makePodObj({ status: {} })
    expect(parseAllContainerStatuses(obj)).toEqual([])
  })

  test('returns [] for pod with empty containerStatuses array', () => {
    const obj = makePodObj({ status: { containerStatuses: [] } })
    expect(parseAllContainerStatuses(obj)).toEqual([])
  })

  test('parses running regular container', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          makeContainerStatus({
            name: 'app',
            image: 'nginx:1.25',
            ready: true,
            restartCount: 0,
            state: { running: { startedAt: '2024-01-01T10:00:00Z' } },
          }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(1)
    expect(entries[0].name).toBe('app')
    expect(entries[0].image).toBe('nginx:1.25')
    expect(entries[0].state).toBe('running')
    expect(entries[0].startedAt).toBe('2024-01-01T10:00:00Z')
    expect(entries[0].ready).toBe(true)
    expect(entries[0].restartCount).toBe(0)
    expect(entries[0].kind).toBe('regular')
  })

  test('takes the image from the spec, not from a digest-only status', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [{ name: 'init', image: 'registry.example.com/team/init:2' }],
        containers: [{ name: 'app', image: 'registry.example.com/team/app:1.2' }],
        ephemeralContainers: [{ name: 'debug', image: 'busybox:1.37' }],
      },
      status: {
        initContainerStatuses: [makeContainerStatus({ name: 'init', image: 'sha256:aaaa' })],
        containerStatuses: [
          makeContainerStatus({
            image: 'sha256:a1228112336b718284bb98a44bb9d0850150a4949abc',
            imageID: 'docker-pullable://registry.example.com/team/app@sha256:2bbd3cabcdef0123456789',
          }),
        ],
        ephemeralContainerStatuses: [makeContainerStatus({ name: 'debug', image: 'sha256:bbbb' })],
      },
    })
    expect(parseAllContainerStatuses(obj).map(c => c.image)).toEqual([
      'registry.example.com/team/init:2', 'registry.example.com/team/app:1.2', 'busybox:1.37',
    ])
  })

  test('falls back to the status image for a container the spec does not name', () => {
    const obj = makePodObj({
      status: { containerStatuses: [makeContainerStatus({ image: 'nginx:1.25' })] },
    })
    expect(parseAllContainerStatuses(obj)[0].image).toBe('nginx:1.25')
  })

  test('parses waiting container with reason (CrashLoopBackOff)', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          makeContainerStatus({
            ready: false,
            restartCount: 5,
            state: {
              waiting: {
                reason: 'CrashLoopBackOff',
                message: 'Back-off 5m0s restarting failed container',
              },
            },
          }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(1)
    expect(entries[0].state).toBe('waiting')
    expect(entries[0].stateDetail).toBe('CrashLoopBackOff')
    expect(entries[0].message).toBe('Back-off 5m0s restarting failed container')
    expect(entries[0].restartCount).toBe(5)
    expect(entries[0].ready).toBe(false)
  })

  test('parses terminated container with exitCode and signal (OOMKilled)', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          makeContainerStatus({
            ready: false,
            restartCount: 2,
            state: {
              terminated: {
                reason: 'OOMKilled',
                exitCode: 137,
                signal: 9,
                finishedAt: '2024-01-01T12:00:00Z',
              },
            },
          }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(1)
    expect(entries[0].state).toBe('terminated')
    expect(entries[0].stateDetail).toBe('OOMKilled')
    expect(entries[0].exitCode).toBe(137)
    expect(entries[0].signal).toBe(9)
    expect(entries[0].finishedAt).toBe('2024-01-01T12:00:00Z')
  })

  test('returns unknown state when container has no state object', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          { name: 'app', image: 'nginx', ready: false, restartCount: 0 },
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].state).toBe('unknown')
  })

  test('parses init containers grouped before regular containers', () => {
    const obj = makePodObj({
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'init-db', image: 'busybox', kind: 'init' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app', image: 'nginx' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(2)
    expect(entries[0].name).toBe('init-db')
    expect(entries[0].kind).toBe('init')
    expect(entries[1].name).toBe('app')
    expect(entries[1].kind).toBe('regular')
  })

  test('parses ephemeral containers after regular containers', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          makeContainerStatus({ name: 'app', image: 'nginx' }),
        ],
        ephemeralContainerStatuses: [
          makeContainerStatus({ name: 'debug', image: 'busybox' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(2)
    expect(entries[0].name).toBe('app')
    expect(entries[0].kind).toBe('regular')
    expect(entries[1].name).toBe('debug')
    expect(entries[1].kind).toBe('ephemeral')
  })

  test('groups containers: init → regular → ephemeral in order', () => {
    const obj = makePodObj({
      status: {
        initContainerStatuses: [makeContainerStatus({ name: 'init-1' })],
        containerStatuses: [makeContainerStatus({ name: 'app' })],
        ephemeralContainerStatuses: [makeContainerStatus({ name: 'debug' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries.map(e => e.name)).toEqual(['init-1', 'app', 'debug'])
  })

  test('correlates spec container for ports', () => {
    const obj = makePodObj({
      spec: {
        containers: [
          {
            name: 'app',
            ports: [
              { containerPort: 8080, protocol: 'TCP', name: 'http' },
              { containerPort: 9090, protocol: 'TCP' },
            ],
          },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].ports).toHaveLength(2)
    expect(entries[0].ports![0]).toEqual({ containerPort: 8080, protocol: 'TCP', name: 'http' })
    expect(entries[0].ports![1]).toEqual({ containerPort: 9090, protocol: 'TCP', name: undefined })
  })

  test('correlates spec container for resources', () => {
    const obj = makePodObj({
      spec: {
        containers: [
          {
            name: 'app',
            resources: {
              requests: { cpu: '100m', memory: '128Mi' },
              limits: { cpu: '500m', memory: '512Mi' },
            },
          },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].resources).toEqual({
      cpuRequest: '100m',
      cpuLimit: '500m',
      memRequest: '128Mi',
      memLimit: '512Mi',
    })
  })

  test('returns undefined resources for best-effort containers (no requests/limits)', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].resources).toBeUndefined()
  })

  test('returns undefined ports when spec has no ports', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app', ports: [] }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    // Empty ports array → ports is undefined (falsy check in mapContainerStatus)
    expect(entries[0].ports).toBeUndefined()
  })

  test('returns entries without metrics fields (metrics merged by consumer)', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].cpuUsage).toBeUndefined()
    expect(entries[0].memoryUsage).toBeUndefined()
  })

  test('parses lastState for restarted container', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [
          makeContainerStatus({
            restartCount: 3,
            lastState: {
              terminated: {
                reason: 'Error',
                exitCode: 1,
                finishedAt: '2024-01-01T11:00:00Z',
              },
            },
          }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].lastState).toBeDefined()
    expect(entries[0].lastState!.state).toBe('terminated')
    expect(entries[0].lastState!.exitCode).toBe(1)
    expect(entries[0].lastState!.finishedAt).toBe('2024-01-01T11:00:00Z')
  })

  test('returns undefined lastState when not present', () => {
    const obj = makePodObj({
      status: {
        containerStatuses: [makeContainerStatus({ lastState: undefined })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].lastState).toBeUndefined()
  })

  test('handles container with no matching spec (graceful fallback)', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'other-container' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    // No crash — ports/resources/envInfo are undefined without spec match
    expect(entries[0].name).toBe('app')
    expect(entries[0].ports).toBeUndefined()
    expect(entries[0].resources).toBeUndefined()
    expect(entries[0].envInfo).toBeUndefined()
  })

  test('handles pod with no spec (graceful fallback)', () => {
    const obj = makePodObj({
      spec: undefined,
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(1)
    expect(entries[0].name).toBe('app')
    expect(entries[0].ports).toBeUndefined()
  })

  test('correlates spec for init containers by name', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          {
            name: 'init-db',
            resources: { requests: { cpu: '50m' } },
          },
        ],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'init-db' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].kind).toBe('init')
    expect(entries[0].resources?.cpuRequest).toBe('50m')
  })

  test('parses envInfo with inline env vars', () => {
    const obj = makePodObj({
      spec: {
        containers: [
          {
            name: 'app',
            env: [
              { name: 'FOO', value: 'bar' },
              { name: 'BAZ', value: 'qux' },
            ],
          },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].envInfo).toBeDefined()
    expect(entries[0].envInfo!.envVars).toHaveLength(2)
    expect(entries[0].envInfo!.envVars[0].name).toBe('FOO')
  })

  test('parses envInfo with envFrom ConfigMap reference', () => {
    const obj = makePodObj({
      spec: {
        containers: [
          {
            name: 'app',
            envFrom: [
              { configMapRef: { name: 'my-config' }, prefix: 'APP_' },
            ],
          },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].envInfo).toBeDefined()
    expect(entries[0].envInfo!.envFrom).toHaveLength(1)
    expect(entries[0].envInfo!.envFrom[0]).toEqual({
      type: 'ConfigMap',
      name: 'my-config',
      prefix: 'APP_',
    })
  })

  test('returns undefined envInfo when no env or envFrom', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].envInfo).toBeUndefined()
  })

  test('correlates spec container for volumeMounts', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          volumeMounts: [
            { name: 'config-vol', mountPath: '/etc/config' },
            { name: 'token-vol', mountPath: '/var/run/secrets', readOnly: true },
            { name: 'cache-vol', mountPath: '/data/cache', subPath: 'app' },
          ],
        }],
      },
      status: { containerStatuses: [makeContainerStatus({ name: 'app' })] },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].volumeMounts).toHaveLength(3)
    expect(entries[0].volumeMounts![0]).toEqual({ name: 'config-vol', mountPath: '/etc/config', readOnly: undefined, subPath: undefined, volumeType: undefined })
    expect(entries[0].volumeMounts![1].readOnly).toBe(true)
    expect(entries[0].volumeMounts![2].subPath).toBe('app')
  })

  test('returns undefined volumeMounts when spec has no volumeMounts', () => {
    const obj = makePodObj({
      spec: { containers: [{ name: 'app' }] },
      status: { containerStatuses: [makeContainerStatus({ name: 'app' })] },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].volumeMounts).toBeUndefined()
  })

  test('returns undefined volumeMounts when spec has empty volumeMounts array', () => {
    const obj = makePodObj({
      spec: { containers: [{ name: 'app', volumeMounts: [] }] },
      status: { containerStatuses: [makeContainerStatus({ name: 'app' })] },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].volumeMounts).toBeUndefined()
  })
})

// =============================================================================
// volumeMount type correlation
// =============================================================================

describe('volumeMount type correlation', () => {
  test('sets volumeType from spec.volumes when available', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          volumeMounts: [
            { name: 'config', mountPath: '/etc/config' },
            { name: 'creds', mountPath: '/etc/creds' },
          ],
        }],
        volumes: [
          { name: 'config', configMap: { name: 'my-cm' } },
          { name: 'creds', secret: { secretName: 'my-secret' } },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })

    const result = parseAllContainerStatuses(obj)
    const mounts = result[0].volumeMounts!
    expect(mounts[0].volumeType).toBe('configMap')
    expect(mounts[1].volumeType).toBe('secret')
  })

  test('leaves volumeType undefined when no spec.volumes', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          volumeMounts: [
            { name: 'data', mountPath: '/data' },
          ],
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })

    const result = parseAllContainerStatuses(obj)
    expect(result[0].volumeMounts![0].volumeType).toBeUndefined()
  })

  test('leaves volumeType undefined for mount name not found in volumes', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          volumeMounts: [
            { name: 'missing-vol', mountPath: '/missing' },
          ],
        }],
        volumes: [
          { name: 'other-vol', emptyDir: {} },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })

    const result = parseAllContainerStatuses(obj)
    expect(result[0].volumeMounts![0].volumeType).toBeUndefined()
  })

  test('correlates pvc and emptyDir volume types', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          volumeMounts: [
            { name: 'storage', mountPath: '/data' },
            { name: 'cache', mountPath: '/cache' },
          ],
        }],
        volumes: [
          { name: 'storage', persistentVolumeClaim: { claimName: 'pvc-1' } },
          { name: 'cache', emptyDir: {} },
        ],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })

    const result = parseAllContainerStatuses(obj)
    const mounts = result[0].volumeMounts!
    expect(mounts[0].volumeType).toBe('pvc')
    expect(mounts[1].volumeType).toBe('emptyDir')
  })
})

// =============================================================================
// Sidecar detection (K8s 1.28+ native sidecars)
// =============================================================================

describe('sidecar detection', () => {
  test('init container with restartPolicy: Always is classified as sidecar', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          { name: 'istio-proxy', restartPolicy: 'Always' },
        ],
        containers: [{ name: 'app' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'istio-proxy' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].name).toBe('istio-proxy')
    expect(entries[0].kind).toBe('sidecar')
    expect(entries[1].name).toBe('app')
    expect(entries[1].kind).toBe('regular')
  })

  test('init container without restartPolicy remains init kind', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          { name: 'db-migrate' },
        ],
        containers: [{ name: 'app' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'db-migrate' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].name).toBe('db-migrate')
    expect(entries[0].kind).toBe('init')
  })

  test('init container with restartPolicy: Never remains init kind', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          { name: 'setup', restartPolicy: 'Never' },
        ],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'setup' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].kind).toBe('init')
  })

  test('mixed init containers: some sidecars, some regular init', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          { name: 'db-migrate' },
          { name: 'istio-proxy', restartPolicy: 'Always' },
          { name: 'log-shipper', restartPolicy: 'Always' },
        ],
        containers: [{ name: 'app' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'db-migrate' }),
          makeContainerStatus({ name: 'istio-proxy' }),
          makeContainerStatus({ name: 'log-shipper' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries.map(e => ({ name: e.name, kind: e.kind }))).toEqual([
      { name: 'db-migrate', kind: 'init' },
      { name: 'istio-proxy', kind: 'sidecar' },
      { name: 'log-shipper', kind: 'sidecar' },
      { name: 'app', kind: 'regular' },
    ])
  })

  test('sidecar without matching spec falls back to init kind', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [],
        containers: [{ name: 'app' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'orphan-init' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    // No spec match → isSidecar is false → kind is 'init'
    expect(entries[0].name).toBe('orphan-init')
    expect(entries[0].kind).toBe('init')
  })

  test('sidecar container still gets spec correlation (ports, resources)', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          {
            name: 'istio-proxy',
            restartPolicy: 'Always',
            ports: [{ containerPort: 15001, protocol: 'TCP' }],
            resources: { requests: { cpu: '10m', memory: '40Mi' } },
          },
        ],
        containers: [{ name: 'app' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'istio-proxy' }),
        ],
        containerStatuses: [
          makeContainerStatus({ name: 'app' }),
        ],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].kind).toBe('sidecar')
    expect(entries[0].ports).toHaveLength(1)
    expect(entries[0].ports![0].containerPort).toBe(15001)
    expect(entries[0].resources?.cpuRequest).toBe('10m')
    expect(entries[0].resources?.memRequest).toBe('40Mi')
  })
})

// =============================================================================
// Spec-based synthesis for Pending pods
// =============================================================================

describe('spec-based synthesis for Pending pods', () => {
  test('synthesizes entries from spec.containers when status has no containerStatuses', () => {
    const obj = makePodObj({
      spec: {
        containers: [
          {
            name: 'app',
            image: 'nginx:1.25',
            ports: [{ containerPort: 80, protocol: 'TCP' }],
            resources: {
              requests: { cpu: '100m', memory: '128Mi' },
              limits: { cpu: '500m', memory: '512Mi' },
            },
          },
        ],
      },
      status: {}, // No containerStatuses
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(1)
    expect(entries[0].name).toBe('app')
    expect(entries[0].image).toBe('nginx:1.25')
    expect(entries[0].kind).toBe('regular')
    expect(entries[0].state).toBe('waiting')
    expect(entries[0].ready).toBe(false)
    expect(entries[0].restartCount).toBe(0)
    expect(entries[0].ports).toHaveLength(1)
    expect(entries[0].resources?.cpuRequest).toBe('100m')
  })

  test('synthesizes init + regular + ephemeral containers from spec', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [{ name: 'init-db', image: 'busybox:latest' }],
        containers: [{ name: 'app', image: 'nginx:1.25' }],
        ephemeralContainers: [{ name: 'debug', image: 'busybox:debug' }],
      },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toHaveLength(3)
    expect(entries.map(e => ({ name: e.name, kind: e.kind }))).toEqual([
      { name: 'init-db', kind: 'init' },
      { name: 'app', kind: 'regular' },
      { name: 'debug', kind: 'ephemeral' },
    ])
    // All should be waiting
    expect(entries.every(e => e.state === 'waiting')).toBe(true)
    expect(entries.every(e => e.ready === false)).toBe(true)
  })

  test('classifies sidecar init containers in synthesized entries', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [
          { name: 'istio-proxy', image: 'istio/proxyv2', restartPolicy: 'Always' },
          { name: 'db-migrate', image: 'flyway' },
        ],
        containers: [{ name: 'app', image: 'nginx' }],
      },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].kind).toBe('sidecar')
    expect(entries[1].kind).toBe('init')
    expect(entries[2].kind).toBe('regular')
  })

  test('does NOT use fallback when partial status exists', () => {
    const obj = makePodObj({
      spec: {
        initContainers: [{ name: 'init-db', image: 'busybox' }],
        containers: [{ name: 'app', image: 'nginx' }],
      },
      status: {
        initContainerStatuses: [
          makeContainerStatus({ name: 'init-db', state: { running: { startedAt: '2024-01-01T00:00:00Z' } } }),
        ],
        // containerStatuses absent -- but initContainerStatuses present
      },
    })
    const entries = parseAllContainerStatuses(obj)
    // Should use normal path, returning only the init container from status
    expect(entries).toHaveLength(1)
    expect(entries[0].name).toBe('init-db')
    expect(entries[0].state).toBe('running')
  })

  test('includes env and volumeMounts in synthesized entries', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          image: 'nginx',
          env: [{ name: 'FOO', value: 'bar' }],
          volumeMounts: [{ name: 'data', mountPath: '/data' }],
        }],
        volumes: [{ name: 'data', emptyDir: {} }],
      },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].envInfo).toBeDefined()
    expect(entries[0].envInfo!.envVars).toHaveLength(1)
    expect(entries[0].volumeMounts).toHaveLength(1)
    expect(entries[0].volumeMounts![0].volumeType).toBe('emptyDir')
  })

  test('synthesized entries have no live-only fields', () => {
    const obj = makePodObj({
      spec: { containers: [{ name: 'app', image: 'nginx' }] },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].startedAt).toBeUndefined()
    expect(entries[0].exitCode).toBeUndefined()
    expect(entries[0].finishedAt).toBeUndefined()
    expect(entries[0].lastState).toBeUndefined()
    expect(entries[0].cpuUsage).toBeUndefined()
    expect(entries[0].memoryUsage).toBeUndefined()
  })

  test('returns [] when status is undefined even with spec.containers present', () => {
    // status: undefined hits the early return at line 284 -- this is NOT a Pending pod,
    // it is a malformed object. Fallback is not reached.
    const obj = makePodObj({
      spec: { containers: [{ name: 'app', image: 'nginx' }] },
      status: undefined,
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toEqual([])
  })

  test('returns [] when status is {} and spec.containers is empty array', () => {
    // Default makePodObj scenario: no containers to synthesize, fallback returns []
    const obj = makePodObj({
      spec: { containers: [] },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries).toEqual([])
  })
})

// =============================================================================
// imagePullPolicy and probes parsing
// =============================================================================

describe('imagePullPolicy and probes parsing', () => {
  test('parses imagePullPolicy from spec container', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app', image: 'nginx', imagePullPolicy: 'Always' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].imagePullPolicy).toBe('Always')
  })

  test('imagePullPolicy is undefined when not set in spec', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app', image: 'nginx' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].imagePullPolicy).toBeUndefined()
  })

  test('parses httpGet liveness probe with timing fields', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          image: 'nginx',
          livenessProbe: {
            httpGet: { path: '/health', port: 8080 },
            initialDelaySeconds: 5,
            periodSeconds: 10,
            timeoutSeconds: 1,
            failureThreshold: 3,
            successThreshold: 1,
          },
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes).toBeDefined()
    expect(entries[0].probes!.liveness).toEqual({
      type: 'httpGet',
      target: ':8080/health',
      initialDelaySeconds: 5,
      periodSeconds: 10,
      timeoutSeconds: 1,
      failureThreshold: 3,
      successThreshold: 1,
    })
  })

  test('parses tcpSocket readiness probe', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'db',
          image: 'postgres',
          readinessProbe: { tcpSocket: { port: 5432 } },
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'db' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes?.readiness).toEqual({
      type: 'tcpSocket',
      target: ':5432',
    })
  })

  test('parses exec startup probe', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          image: 'custom',
          startupProbe: { exec: { command: ['cat', '/tmp/healthy'] } },
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes?.startup).toEqual({
      type: 'exec',
      target: 'cat /tmp/healthy',
    })
  })

  test('parses grpc probe', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'grpc-svc',
          image: 'grpc-app',
          livenessProbe: { grpc: { port: 50051, service: 'health.v1' } },
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'grpc-svc' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes?.liveness).toEqual({
      type: 'grpc',
      target: ':50051/health.v1',
    })
  })

  test('probes undefined when container has no probes', () => {
    const obj = makePodObj({
      spec: {
        containers: [{ name: 'app', image: 'nginx' }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes).toBeUndefined()
  })

  test('parses multiple probes on same container', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          image: 'nginx',
          livenessProbe: { httpGet: { path: '/live', port: 8080 } },
          readinessProbe: { httpGet: { path: '/ready', port: 8080 } },
          startupProbe: { tcpSocket: { port: 8080 } },
        }],
      },
      status: {
        containerStatuses: [makeContainerStatus({ name: 'app' })],
      },
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].probes?.liveness?.type).toBe('httpGet')
    expect(entries[0].probes?.readiness?.type).toBe('httpGet')
    expect(entries[0].probes?.startup?.type).toBe('tcpSocket')
  })

  test('imagePullPolicy and probes in synthesized entries (Pending pod)', () => {
    const obj = makePodObj({
      spec: {
        containers: [{
          name: 'app',
          image: 'nginx',
          imagePullPolicy: 'Never',
          livenessProbe: { httpGet: { path: '/', port: 80 } },
        }],
      },
      status: {},
    })
    const entries = parseAllContainerStatuses(obj)
    expect(entries[0].imagePullPolicy).toBe('Never')
    expect(entries[0].probes?.liveness?.type).toBe('httpGet')
  })
})

// =============================================================================
// parseProbes direct export
// =============================================================================

describe('parseProbes (direct export)', () => {
  test('returns undefined for container with no probes', () => {
    expect(parseProbes({ name: 'app', image: 'nginx' })).toBeUndefined()
  })

  test('parses liveness probe from spec container', () => {
    const result = parseProbes({
      livenessProbe: { httpGet: { path: '/health', port: 8080 }, periodSeconds: 10 },
    })
    expect(result).toBeDefined()
    expect(result!.liveness?.type).toBe('httpGet')
    expect(result!.liveness?.target).toBe(':8080/health')
    expect(result!.liveness?.periodSeconds).toBe(10)
  })

  test('returns undefined for probe with unrecognized handler', () => {
    const result = parseProbes({
      livenessProbe: { unknown: { foo: 'bar' } },
    })
    expect(result).toBeUndefined()
  })
})
