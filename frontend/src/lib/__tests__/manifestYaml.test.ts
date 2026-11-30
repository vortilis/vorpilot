/**
 * manifestYaml.test.ts — a manifest re-serialized on its way to the
 * cluster means to Scout what the text meant. Strings YAML 1.1 reads as
 * something else keep their quotes; unquoted values stay what Scout makes of
 * them. The expected values below are what sigs.k8s.io/yaml.YAMLToJSON gives.
 */
import { describe, expect, test } from 'vitest'
import { parseAllManifests, parseManifest, parseManifestDocument, stringifyManifest } from '@/lib/manifestYaml'

/** Through the frontend and back, as Save does it. */
const roundTrip = (text: string) => stringifyManifest(parseManifest(text))

describe('stringifyManifest', () => {
  test.each(['yes', 'no', 'on', 'off', 'y', 'n', 'Yes', 'NO', 'true', 'null', '~', '010', '1_000', '0o7'])(
    'keeps the string %s quoted',
    (value) => {
      expect(stringifyManifest({ metadata: { annotations: { key: value } } })).toContain(`key: "${value}"`)
    },
  )

  test('a key that YAML 1.1 reads as a boolean stays a string key', () => {
    expect(stringifyManifest({ y: 1, n: 2 })).toBe('"y": 1\n"n": 2\n')
  })

  test('real booleans, numbers and null stay as they are', () => {
    const spec = { replicas: 3, hostNetwork: true, nodeName: null, image: 'nginx:1.25' }
    expect(stringifyManifest(spec)).toBe('replicas: 3\nhostNetwork: true\nnodeName: null\nimage: nginx:1.25\n')
  })

  test('writes no YAML directive', () => {
    expect(stringifyManifest({ a: 1 })).not.toContain('%YAML')
  })
})

describe('a manifest through the frontend', () => {
  test('the PV annotations of the report keep their quotes', () => {
    expect(roundTrip('annotations:\n  pv.kubernetes.io/bind-completed: "yes"\n'))
      .toBe('annotations:\n  pv.kubernetes.io/bind-completed: "yes"\n')
  })

  test.each([
    ['hostNetwork: yes', { hostNetwork: true }],
    ['readOnly: on', { readOnly: true }],
    ['privileged: n', { privileged: false }],
    ['stdin: Yes', { stdin: true }],
  ])('an unquoted boolean stays a boolean: %s', (text, value) => {
    expect(parseManifest(roundTrip(text))).toEqual(value)
  })

  test.each([
    ['defaultMode: 0400', { defaultMode: 256 }],
    ['defaultMode: 0644', { defaultMode: 420 }],
    ['replicas: 1_000', { replicas: 1000 }],
    ['mask: 0b101', { mask: 5 }],
    ['mode: 0o7', { mode: 7 }],
  ])('an unquoted number keeps its value: %s', (text, value) => {
    expect(parseManifest(text)).toEqual(value)
    expect(parseManifest(roundTrip(text))).toEqual(value)
  })

  test.each(['12:30:00', '2001-01-01', '2001-01-01T10:00:00Z'])('%s stays a string, not a time', (value) => {
    expect(parseManifest(`at: ${value}`)).toEqual({ at: value })
    expect(parseManifest(roundTrip(`at: ${value}`))).toEqual({ at: value })
  })

  test('the document and multi-document readers read the same', () => {
    expect(parseManifestDocument('a: yes\nb: 0644').toJS()).toEqual({ a: true, b: 420 })
    const docs = parseAllManifests('a: yes\n---\nb: 0644\n') as unknown as Array<{ toJS(): unknown }>
    expect(docs.map(d => d.toJS())).toEqual([{ a: true }, { b: 420 }])
  })
})
