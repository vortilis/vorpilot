/**
 * secretKinds.test.ts — the Secret composer: each type's layout and data
 * (text into stringData, files into data), the registry login and its
 * .dockerconfigjson, basic-auth's "one of the two", a type switch that drops a
 * layout's data but keeps Opaque's rows for another type, the checks (keyed
 * data[<key>] where the server puts them), and the PEM hint.
 */
import { describe, it, expect } from 'vitest'
import {
  DEFAULT_REGISTRY, SECRET_TYPES, dockerConfigJson, initialSecretState, layoutOf, pemHint, secretChecks, secretData,
  secretHasContent, switchType, type SecretState,
} from '../secretKinds'
import { newRow } from '../dataRows'

const text = (value: string) => ({ text: value, binary: null })
const state = (patch: Partial<SecretState>): SecretState => ({ ...initialSecretState(), ...patch })

describe('secret layouts', () => {
  it('knows its types; any other type gets Opaque’s rows', () => {
    expect(layoutOf('kubernetes.io/tls')).toBe('tls')
    expect(layoutOf('Opaque')).toBe('opaque')
    expect(layoutOf('example.com/custom')).toBe('opaque')
  })

  it('Opaque: text rows into stringData, files into data', () => {
    const rows = [newRow('user', text('admin')), newRow('blob', { text: '', binary: { base64: '/w==', bytes: 1, name: 'blob' } })]
    expect(secretData(state({ rows }))).toEqual({ stringData: { user: 'admin' }, data: { blob: '/w==' } })
  })

  it('tls: the pair and additional keys; a DER file goes into data', () => {
    const s = state({
      type: SECRET_TYPES.tls,
      own: { 'tls.crt': { text: '', binary: { base64: 'MII=', bytes: 2, name: 'c.der' } }, 'tls.key': text('KEY') },
      rows: [newRow('ca.crt', text('CA')), newRow('tls.key', text('dup'))],
    })
    expect(secretData(s)).toEqual({ stringData: { 'tls.key': 'KEY', 'ca.crt': 'CA' }, data: { 'tls.crt': 'MII=' } })
  })

  it('basic-auth: once either is set both keys go, an empty value allowed; neither is an error', () => {
    const one = state({ type: SECRET_TYPES['basic-auth'], own: { username: text('admin') } })
    expect(secretData(one).stringData).toEqual({ username: 'admin', password: '' })
    const none = state({ type: SECRET_TYPES['basic-auth'] })
    expect(secretData(none).stringData).toEqual({})
    expect(secretChecks(none)).toEqual({ 'data[username]': 'Enter a username, a password or both' })
  })

  it('dockerconfigjson: one registry, auth from UTF-8, email only when given', () => {
    const json = JSON.parse(dockerConfigJson({ server: DEFAULT_REGISTRY, username: 'jo', password: 'pässwörd', email: '' }))
    expect(json).toEqual({ auths: { [DEFAULT_REGISTRY]: { username: 'jo', password: 'pässwörd', auth: 'am86cMOkc3N3w7ZyZA==' } } })
    const withEmail = JSON.parse(dockerConfigJson({ server: 'r.example.com', username: 'a', password: 'b', email: ' a@b.c ' }))
    expect(withEmail.auths['r.example.com'].email).toBe('a@b.c')
  })

  it('dockerconfigjson: the key is written once a login is typed; the login is required', () => {
    const empty = state({ type: SECRET_TYPES.dockerconfigjson })
    expect(secretData(empty).stringData).toEqual({})
    expect(secretChecks(empty)).toEqual({ 'login.username': 'Required', 'login.password': 'Required' })
    const s = state({ type: SECRET_TYPES.dockerconfigjson, login: { server: '', username: 'a', password: 'b', email: '' } })
    expect(Object.keys(secretData(s).stringData)).toEqual(['.dockerconfigjson'])
    expect(secretChecks(s)).toEqual({ 'login.server': 'Required' })
  })

  it('checks each type’s required keys where the server reports them, and the typed type', () => {
    expect(secretChecks(state({ type: SECRET_TYPES.tls, own: { 'tls.crt': text('C') } }))).toEqual({ 'data[tls.key]': 'Required' })
    expect(secretChecks(state({ type: SECRET_TYPES['ssh-auth'] }))).toEqual({ 'data[ssh-privatekey]': 'Required' })
    expect(secretChecks(state({ type: '', other: true }))).toEqual({ type: 'Required' })
    expect(secretChecks(state({ rows: [newRow('bad key', text('x'))] }))).toEqual({ data: 'Some rows below need fixing' })
  })

  it('refuses a typed value the hub cannot send as text, on its key', () => {
    const s = state({ type: SECRET_TYPES['ssh-auth'], own: { 'ssh-privatekey': text('a\u2028b') } })
    expect(secretChecks(s)['data[ssh-privatekey]']).toContain('From file')
  })
})

describe('type switches', () => {
  it('a new layout starts empty; Opaque and another type share their rows', () => {
    const rows = [newRow('a', text('1'))]
    const opaque = state({ rows })
    expect(switchType(opaque, 'example.com/x', true)).toMatchObject({ type: 'example.com/x', other: true, rows })
    expect(switchType(opaque, SECRET_TYPES.tls, false)).toEqual({ ...initialSecretState(), type: SECRET_TYPES.tls })
  })

  it('knows when a switch would drop something', () => {
    expect(secretHasContent(initialSecretState())).toBe(false)
    expect(secretHasContent(state({ rows: [newRow()] }))).toBe(false)
    expect(secretHasContent(state({ own: { 'tls.key': text('k') } }))).toBe(true)
    expect(secretHasContent(state({ login: { server: 'r.example.com', username: '', password: '', email: '' } }))).toBe(true)
  })
})

describe('pemHint', () => {
  it('hints when a value does not look like PEM, binary included', () => {
    expect(pemHint(text(''), 'certificate')).toBeNull()
    expect(pemHint(text('-----BEGIN CERTIFICATE-----\nMII…'), 'certificate')).toBeNull()
    expect(pemHint(text('-----BEGIN EC PRIVATE KEY-----'), 'key')).toBeNull()
    expect(pemHint(text('not a cert'), 'certificate')).toContain('PEM certificate')
    expect(pemHint({ text: '', binary: { base64: 'MII=', bytes: 2, name: 'c.der' } }, 'certificate')).toContain('PEM')
  })
})
