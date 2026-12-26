/**
 * manifestYaml.test.ts — a manifest re-serialized on its way to the
 * cluster means to Scout what the text meant. Strings YAML 1.1 reads as
 * something else keep their quotes; unquoted values stay what Scout makes of
 * them. The expected values below are what sigs.k8s.io/yaml.YAMLToJSON gives.
 */
import { describe, expect, test } from 'vitest'
import { parseAllManifests, parseManifest, parseManifestDocument, sameManifest, stringifyManifest } from '@/lib/manifestYaml'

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

  // Scout's reader refuses or changes these as plain text or as a block; found by
  // reading random texts back with sigs.k8s.io/yaml.
  test.each([
    ['a tab first', '\tgo build\nall: build\n', String.raw`"\tgo build`],
    ['a tab after empty lines', '\n\n\tx', String.raw`\tx"`],
    ['a tab after spaces', '  \tx\ny', String.raw`"  \tx`],
    ['lines of spaces alone', '  \n\n', String.raw`\n\n"`],
    ['a line separator', 'last \u2028 line', String.raw`"last \u2028 line"`],
    ['a paragraph separator', 'a\u2029b', String.raw`"a\u2029b"`],
    ['a byte order mark', 'a\uFEFFb', String.raw`"a\uFEFFb"`],
    // Long enough for the library to break the lines inside the quotes.
    ['a line of one space', '\t@echo building the project\n \nall: build\n', String.raw`project\n \nall: build\n"`],
    ['a long line of emoji', `\t${'x'.repeat(71)}${'😀'.repeat(40)}\n`, '😀'.repeat(40)],
  ])('text with %s goes in double quotes, escaped', (_, text, written) => {
    const yaml = stringifyManifest({ data: { key: text }, list: [text] })
    expect(yaml).toContain(written)
    expect(yaml).not.toMatch(/[\u2028\u2029\uFEFF]|\|/)
    expect(parseManifest(yaml)).toEqual({ data: { key: text }, list: [text] })
  })

  test('long text is not folded', () => {
    const text = `  ${'read the rules below '.repeat(8)}\n1. no builds on Friday\n`
    const yaml = stringifyManifest({ data: { motd: text }, line: 'word '.repeat(40) + 'end' })
    expect(yaml).toContain('motd: |')
    expect(yaml.split('\n').filter(Boolean)).toHaveLength(5)
    expect(parseManifest(yaml)).toEqual({ data: { motd: text }, line: 'word '.repeat(40) + 'end' })
  })

  test('other text of several lines stays a readable block', () => {
    expect(stringifyManifest({ run: 'set -e\n\tmake\n' })).toBe('run: |\n  set -e\n  \tmake\n')
  })

  test.each([
    ['\u007F', '007F'], ['\u0085', '0085'], ['\u0090', '0090'], ['\u009F', '009F'], ['\uFFFE', 'FFFE'], ['\uFFFF', 'FFFF'],
  ])('a control character is escaped, in a key too: %j', (character, code) => {
    const value = { [`k${character}`]: `a ${character} b` }
    const yaml = stringifyManifest(value)
    expect(yaml).toBe(`"k\\u${code}": "a \\u${code} b"\n`)
    expect(parseManifest(yaml)).toEqual(value)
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

  test('integers written back with exactIntegers keep every digit', () => {
    const text = 'big: 9007199254740993\nmax: 18446744073709551615\nneg: -9007199254740993\nport: 80\n'
    expect(stringifyManifest(parseManifest(text, { exactIntegers: true }))).toBe(text)
    expect(stringifyManifest(parseManifest('mode: 0400\nsep: 1_000\noct: 0o7\nf: 1.5\n', { exactIntegers: true })))
      .toBe('mode: 256\nsep: 1000\noct: 7\nf: 1.5\n')
  })

  test('sameManifest looks at the values alone', () => {
    const a = 'b: "x" # note\na:\n  d: 1\n  c: [1, 2]\n'
    expect(sameManifest(a, 'a:\n  c:\n    - 1\n    - 2\n  d: 1\nb: x\n')).toBe(true)
    expect(sameManifest(a, 'a:\n  c: [2, 1]\n  d: 1\nb: x\n')).toBe(false)
    expect(sameManifest('v: "1"', 'v: 1.0')).toBe(false)
    expect(sameManifest('v: 9007199254740993', 'v: 9007199254740992')).toBe(false)
  })

  test('the document and multi-document readers read the same', () => {
    expect(parseManifestDocument('a: yes\nb: 0644').toJS()).toEqual({ a: true, b: 420 })
    const docs = parseAllManifests('a: yes\n---\nb: 0644\n') as unknown as Array<{ toJS(): unknown }>
    expect(docs.map(d => d.toJS())).toEqual([{ a: true }, { b: 420 }])
  })
})
