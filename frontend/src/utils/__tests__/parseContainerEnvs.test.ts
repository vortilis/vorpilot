/**
 * parseContainerEnvs.test.ts - Unit tests for parseContainerEnvs utility
 */
import { describe, test, expect } from 'vitest'
import { parseContainerEnvs } from '@/utils/parseContainerEnvs'
import type { ParsedResource } from '@/composables/useResourceDetail'

// Helper to create a minimal ParsedResource for testing
function makePodResource(spec: Record<string, unknown>): ParsedResource {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: {
      name: 'test-pod',
      uid: 'test-uid',
      creationTimestamp: '2026-01-01T00:00:00Z',
      resourceVersion: '1',
    },
    spec,
  }
}

describe('parseContainerEnvs', () => {
  describe('Pod — envSource: pod', () => {
    test('inline value env returns value source', () => {
      const resource = makePodResource({
        containers: [{ name: 'app', env: [{ name: 'MY_VAR', value: 'hello' }] }],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result).toHaveLength(1)
      expect(result[0].containerName).toBe('app')
      expect(result[0].containerType).toBe('regular')
      expect(result[0].envVars[0]).toEqual({ name: 'MY_VAR', displayValue: 'hello', source: 'value' })
    })

    test('empty string value shows (empty)', () => {
      const resource = makePodResource({
        containers: [{ name: 'app', env: [{ name: 'EMPTY_VAR', value: '' }] }],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0].displayValue).toBe('(empty)')
    })

    test('configMapKeyRef returns configMap source with ref display', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            env: [{ name: 'DB_HOST', valueFrom: { configMapKeyRef: { name: 'my-config', key: 'db.host' } } }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: 'DB_HOST',
        displayValue: 'my-config → db.host',
        source: 'configMap',
      })
    })

    test('secretKeyRef returns secret source — value NOT resolved', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            env: [{ name: 'DB_PASS', valueFrom: { secretKeyRef: { name: 'my-secret', key: 'password' } } }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: 'DB_PASS',
        displayValue: 'my-secret → password',
        source: 'secret',
      })
    })

    test('fieldRef returns fieldRef source with fieldPath', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            env: [{ name: 'POD_NAME', valueFrom: { fieldRef: { fieldPath: 'metadata.name' } } }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: 'POD_NAME',
        displayValue: 'metadata.name',
        source: 'fieldRef',
      })
    })

    test('resourceFieldRef returns resourceFieldRef source', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            env: [{ name: 'CPU_LIMIT', valueFrom: { resourceFieldRef: { resource: 'limits.cpu' } } }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: 'CPU_LIMIT',
        displayValue: 'limits.cpu',
        source: 'resourceFieldRef',
      })
    })

    test('envFrom ConfigMap shows envFrom-configMap source', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            envFrom: [{ configMapRef: { name: 'app-config' } }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: '',
        displayValue: 'from ConfigMap "app-config"',
        source: 'envFrom-configMap',
      })
    })

    test('envFrom Secret shows envFrom-secret source', () => {
      const resource = makePodResource({
        containers: [
          {
            name: 'app',
            envFrom: [{ secretRef: { name: 'app-secrets' }, prefix: 'APP_' }],
          },
        ],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result[0].envVars[0]).toEqual({
        name: '',
        displayValue: '[prefix: APP_] from Secret "app-secrets"',
        source: 'envFrom-secret',
      })
    })

    test('container with no env is skipped — returns empty array', () => {
      const resource = makePodResource({
        containers: [{ name: 'app' }],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result).toHaveLength(0)
    })

    test('three container types: init first, then regular, then ephemeral', () => {
      const resource = makePodResource({
        initContainers: [{ name: 'init', env: [{ name: 'INIT_VAR', value: 'x' }] }],
        containers: [{ name: 'main', env: [{ name: 'MAIN_VAR', value: 'y' }] }],
        ephemeralContainers: [{ name: 'debug', env: [{ name: 'DEBUG_VAR', value: 'z' }] }],
      })
      const result = parseContainerEnvs(resource, 'pod')
      expect(result).toHaveLength(3)
      expect(result[0].containerType).toBe('init')
      expect(result[0].containerName).toBe('init')
      expect(result[1].containerType).toBe('regular')
      expect(result[1].containerName).toBe('main')
      expect(result[2].containerType).toBe('ephemeral')
      expect(result[2].containerName).toBe('debug')
    })
  })

  describe('Deployment — envSource: podTemplate', () => {
    test('resolves spec.template.spec.containers correctly', () => {
      const resource: ParsedResource = {
        apiVersion: 'apps/v1',
        kind: 'Deployment',
        metadata: { name: 'my-deploy', uid: 'uid', creationTimestamp: '', resourceVersion: '1' },
        spec: {
          template: {
            spec: {
              containers: [{ name: 'web', env: [{ name: 'PORT', value: '8080' }] }],
            },
          },
        },
      }
      const result = parseContainerEnvs(resource, 'podTemplate')
      expect(result).toHaveLength(1)
      expect(result[0].containerName).toBe('web')
      expect(result[0].envVars[0].name).toBe('PORT')
    })
  })

  describe('CronJob — envSource: cronJobTemplate', () => {
    test('resolves spec.jobTemplate.spec.template.spec.containers correctly', () => {
      const resource: ParsedResource = {
        apiVersion: 'batch/v1',
        kind: 'CronJob',
        metadata: { name: 'my-cron', uid: 'uid', creationTimestamp: '', resourceVersion: '1' },
        spec: {
          jobTemplate: {
            spec: {
              template: {
                spec: {
                  containers: [{ name: 'job', env: [{ name: 'JOB_ENV', value: 'batch' }] }],
                },
              },
            },
          },
        },
      }
      const result = parseContainerEnvs(resource, 'cronJobTemplate')
      expect(result).toHaveLength(1)
      expect(result[0].containerName).toBe('job')
      expect(result[0].envVars[0]).toEqual({ name: 'JOB_ENV', displayValue: 'batch', source: 'value' })
    })
  })

  describe('Edge cases', () => {
    test('resource without spec returns empty array', () => {
      const resource: ParsedResource = {
        apiVersion: 'v1',
        kind: 'Pod',
        metadata: { name: 'x', uid: 'uid', creationTimestamp: '', resourceVersion: '1' },
      }
      const result = parseContainerEnvs(resource, 'pod')
      expect(result).toHaveLength(0)
    })

    test('podTemplate with missing template returns empty array', () => {
      const resource: ParsedResource = {
        apiVersion: 'apps/v1',
        kind: 'Deployment',
        metadata: { name: 'x', uid: 'uid', creationTimestamp: '', resourceVersion: '1' },
        spec: {},
      }
      const result = parseContainerEnvs(resource, 'podTemplate')
      expect(result).toHaveLength(0)
    })

    test('cronJobTemplate with partial path returns empty array', () => {
      const resource: ParsedResource = {
        apiVersion: 'batch/v1',
        kind: 'CronJob',
        metadata: { name: 'x', uid: 'uid', creationTimestamp: '', resourceVersion: '1' },
        spec: { jobTemplate: {} },
      }
      const result = parseContainerEnvs(resource, 'cronJobTemplate')
      expect(result).toHaveLength(0)
    })
  })
})
