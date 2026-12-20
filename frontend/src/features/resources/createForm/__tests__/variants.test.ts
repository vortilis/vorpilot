/**
 * variants.test.ts — fields with one shape out of several: the choice is read
 * from the object, and switching drops the other shapes with their drafts
 * (env var sources, envFrom, update strategies, volume sources).
 */
import { describe, expect, it } from 'vitest'
import { createDoc, invalidInputs, writeText } from '../formDoc'
import {
  PROBE_HANDLERS, envFromSourceOf, envSourceOf, handlerOf, isChosenVariant, seccompTypeOf, setEnvFromSource, setEnvSource,
  setHandler, setSeccompType, setStrategyType, setVolumeSource, strategyTypeOf,
} from '../variants'
import { volumeSourceOf } from '../workloadOwnership'

describe('env var sources', () => {
  it('reads the source from the object and switches it, dropping the old one', () => {
    const doc = createDoc({ env: [{ name: 'A', value: 'x' }] })
    expect(envSourceOf(doc, ['env', 0])).toBe('value')
    setEnvSource(doc, ['env', 0], 'secretKeyRef')
    expect(doc.object.env).toEqual([{ name: 'A', valueFrom: { secretKeyRef: {} } }])
    expect(envSourceOf(doc, ['env', 0])).toBe('secretKeyRef')
    writeText(doc, ['env', 0, 'valueFrom', 'secretKeyRef', 'key'], 'string', 'password')
    setEnvSource(doc, ['env', 0], 'fieldRef')
    expect(doc.object.env).toEqual([{ name: 'A', valueFrom: { fieldRef: {} } }])
    setEnvSource(doc, ['env', 0], 'value')
    expect(doc.object.env).toEqual([{ name: 'A' }])
  })

  it('drops the drafts of the old source', () => {
    const doc = createDoc({ env: [{ name: 'A' }] })
    writeText(doc, ['env', 0, 'value'], 'integer', 'x')
    setEnvSource(doc, ['env', 0], 'configMapKeyRef')
    expect(invalidInputs(doc)).toEqual([])
  })

  it('moves an envFrom between a ConfigMap and a Secret keeping its name', () => {
    const doc = createDoc({ envFrom: [{ configMapRef: { name: 'app' }, prefix: 'APP_' }] })
    expect(envFromSourceOf(doc, ['envFrom', 0])).toBe('configMapRef')
    setEnvFromSource(doc, ['envFrom', 0], 'secretRef')
    expect(doc.object.envFrom).toEqual([{ prefix: 'APP_', secretRef: { name: 'app' } }])
  })
})

describe('update strategies', () => {
  it('drops rollingUpdate with the old type and leaves the default unset', () => {
    const doc = createDoc({ spec: { strategy: { rollingUpdate: { maxSurge: 1 } } } })
    expect(strategyTypeOf(doc, ['spec', 'strategy'], 'RollingUpdate')).toBe('RollingUpdate')
    setStrategyType(doc, ['spec', 'strategy'], 'Recreate', 'RollingUpdate')
    expect(doc.object.spec).toEqual({ strategy: { type: 'Recreate' } })
    setStrategyType(doc, ['spec', 'strategy'], 'RollingUpdate', 'RollingUpdate')
    expect(doc.object.spec).toEqual({})
  })
})

describe('probe and hook handlers', () => {
  it('reads the handler from the object and switches it, keeping the timings', () => {
    const doc = createDoc({ probe: { httpGet: { path: '/h', port: 8080 }, periodSeconds: 5 } })
    expect(handlerOf(doc, ['probe'], PROBE_HANDLERS)).toBe('httpGet')
    setHandler(doc, ['probe'], PROBE_HANDLERS, 'exec')
    expect(doc.object.probe).toEqual({ periodSeconds: 5, exec: {} })
    expect(handlerOf(createDoc({ probe: {} }), ['probe'], PROBE_HANDLERS)).toBeNull()
  })
})

describe('seccomp', () => {
  it('drops the localhost profile with any other type, and the profile with none', () => {
    const doc = createDoc({ sc: { seccompProfile: { type: 'Localhost', localhostProfile: 'p.json' } } })
    expect(seccompTypeOf(doc, ['sc', 'seccompProfile'])).toBe('Localhost')
    setSeccompType(doc, ['sc', 'seccompProfile'], 'RuntimeDefault')
    expect(doc.object.sc).toEqual({ seccompProfile: { type: 'RuntimeDefault' } })
    setSeccompType(doc, ['sc', 'seccompProfile'], '')
    expect(doc.object.sc).toEqual({})
  })
})

describe('isChosenVariant', () => {
  it('keeps an env var’s chosen source, an envFrom’s and a volume’s, and nothing else', () => {
    const env = ['spec', 'containers', 0, 'env', 2]
    expect(isChosenVariant([...env, 'valueFrom'])).toBe(true)
    expect(isChosenVariant([...env, 'valueFrom', 'fieldRef'])).toBe(true)
    expect(isChosenVariant(['spec', 'containers', 0, 'envFrom', 1, 'configMapRef'])).toBe(true)
    expect(isChosenVariant(['spec', 'volumes', 0, 'emptyDir'])).toBe(true)
    expect(isChosenVariant(['spec', 'containers', 0, 'resources', 'limits'])).toBe(false)
    expect(isChosenVariant([...env, 'valueFrom', 'fieldRef', 'extra'])).toBe(false)
    expect(isChosenVariant(['spec', 'selector'])).toBe(false)
  })
})

describe('volume sources', () => {
  it('switches the source, keeps the name, and goes to "other" with no source', () => {
    const doc = createDoc({ volumes: [{ name: 'data', emptyDir: { medium: 'Memory' } }] })
    setVolumeSource(doc, ['volumes', 0], 'configMap')
    expect(doc.object.volumes).toEqual([{ name: 'data', configMap: {} }])
    setVolumeSource(doc, ['volumes', 0], 'other')
    expect(doc.object.volumes).toEqual([{ name: 'data' }])
    expect(volumeSourceOf((doc.object.volumes as object[])[0])).toBe('other')
  })
})
