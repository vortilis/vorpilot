/**
 * secretKinds.ts — the Secret composer of the create page: the types it lays
 * out, the keys each type holds, the registry login a dockerconfigjson Secret
 * is built from, the checks before any call, and the object's data. Pure.
 *
 * The composer's state (SecretState) is the source; the object's stringData
 * and data are written from it after every edit (secretData). Text goes into
 * stringData, a binary file into data (base64). The API server merges
 * stringData into data before it checks anything, so its errors name
 * data[<key>] whichever map the value is in.
 *
 * A type's own keys have fields of their own (tls.crt, username…); any other
 * key goes in the type's "Additional keys" rows (ca.crt next to a TLS pair,
 * known_hosts next to an SSH key). Opaque and any type the composer does not
 * know have rows only. A type typed in that the composer knows gets its
 * layout.
 */
import {
  emptyValue, hasValue, rowErrors, rowsHaveContent, splitRows, textProblem, type DataRow, type DataValue,
} from './dataRows'
import { utf8ToBase64 } from './fileValue'

export type SecretLayout = 'opaque' | 'dockerconfigjson' | 'tls' | 'basic-auth' | 'ssh-auth'

export const SECRET_TYPES: Record<Exclude<SecretLayout, 'opaque'>, string> = {
  dockerconfigjson: 'kubernetes.io/dockerconfigjson',
  tls: 'kubernetes.io/tls',
  'basic-auth': 'kubernetes.io/basic-auth',
  'ssh-auth': 'kubernetes.io/ssh-auth',
}

/** The type choice: the known types and "Other type" (typed in). */
export const OTHER_TYPE = 'other'
export const TYPE_OPTIONS = [
  { value: 'Opaque', label: 'Opaque' },
  { value: SECRET_TYPES.dockerconfigjson, label: 'Registry login (dockerconfigjson)' },
  { value: SECRET_TYPES.tls, label: 'TLS certificate (tls)' },
  { value: SECRET_TYPES['basic-auth'], label: 'Username and password (basic-auth)' },
  { value: SECRET_TYPES['ssh-auth'], label: 'SSH key (ssh-auth)' },
  { value: OTHER_TYPE, label: 'Other type' },
] as const

/** The layout of a type: its own, or Opaque's rows for a type the composer does not know. */
export function layoutOf(type: string): SecretLayout {
  const known = (Object.keys(SECRET_TYPES) as (keyof typeof SECRET_TYPES)[]).find(layout => SECRET_TYPES[layout] === type)
  return known ?? 'opaque'
}

/** The keys a layout has fields for. */
export const OWN_KEYS: Record<SecretLayout, readonly string[]> = {
  opaque: [],
  dockerconfigjson: ['.dockerconfigjson'],
  tls: ['tls.crt', 'tls.key'],
  'basic-auth': ['username', 'password'],
  'ssh-auth': ['ssh-privatekey'],
}

export const DEFAULT_REGISTRY = 'https://index.docker.io/v1/'

export interface RegistryLogin {
  server: string
  username: string
  password: string
  email: string
}

export function emptyLogin(): RegistryLogin {
  return { server: DEFAULT_REGISTRY, username: '', password: '', email: '' }
}

/** The .dockerconfigjson a login makes: one registry, auth = base64 of "user:password" in UTF-8. */
export function dockerConfigJson(login: RegistryLogin): string {
  const entry: Record<string, string> = {
    username: login.username,
    password: login.password,
    auth: utf8ToBase64(`${login.username}:${login.password}`),
  }
  if (login.email.trim()) entry.email = login.email.trim()
  return JSON.stringify({ auths: { [login.server.trim()]: entry } })
}

/** The composer's state; the object's data is written from it. */
export interface SecretState {
  /** The type as sent ("Opaque", "kubernetes.io/tls", or one typed in). */
  type: string
  /** "Other type" is chosen: the type is typed in. */
  other: boolean
  /** The values of the layout's own keys. */
  own: Record<string, DataValue>
  /** Opaque's keys, or a typed layout's additional keys. */
  rows: DataRow[]
  /** dockerconfigjson: the login the key is built from. */
  login: RegistryLogin
}

export function initialSecretState(): SecretState {
  return { type: 'Opaque', other: false, own: {}, rows: [], login: emptyLogin() }
}

/** Whether the state holds anything the user entered (a type switch would drop it). */
export function secretHasContent(state: SecretState): boolean {
  if (Object.values(state.own).some(hasValue) || rowsHaveContent(state.rows)) return true
  const login = state.login
  return Boolean(login.username || login.password || login.email || login.server !== DEFAULT_REGISTRY)
}

/** The state after a switch to another type: a layout change starts empty; Opaque and other types share theirs. */
export function switchType(state: SecretState, type: string, other: boolean): SecretState {
  const sameLayout = layoutOf(type) === layoutOf(state.type)
  return sameLayout ? { ...state, type, other } : { ...initialSecretState(), type, other }
}

/** stringData (text) and data (binary, base64) as the state writes them. */
export function secretData(state: SecretState): { stringData: Record<string, string>; data: Record<string, string> } {
  const layout = layoutOf(state.type)
  const own = OWN_KEYS[layout]
  const stringData: Record<string, string> = {}
  const data: Record<string, string> = {}
  const value = (key: string) => state.own[key] ?? emptyValue()
  const put = (key: string) => {
    const v = value(key)
    if (v.binary) data[key] = v.binary.base64
    else stringData[key] = v.text
  }
  if (layout === 'dockerconfigjson') {
    const login = state.login
    if (login.username || login.password) stringData['.dockerconfigjson'] = dockerConfigJson(login)
  } else if (layout === 'basic-auth') {
    // One of the two is enough, and an empty value is allowed: once either is set, both keys go.
    if (own.some(key => hasValue(value(key)))) own.forEach(put)
  } else {
    for (const key of own) if (hasValue(value(key))) put(key)
  }
  const rows = splitRows(state.rows, own)
  Object.assign(stringData, rows.text)
  Object.assign(data, rows.binary)
  return { stringData, data }
}

/** Login field errors, keyed by the login field. */
export type LoginErrors = Partial<Record<keyof RegistryLogin, string>>

export function loginErrors(login: RegistryLogin): LoginErrors {
  const errors: LoginErrors = {}
  if (!login.server.trim()) errors.server = 'Required'
  if (!login.username) errors.username = 'Required'
  if (!login.password) errors.password = 'Required'
  return errors
}

/** Where a login field's error is kept in the form's errors (the object has no such path). */
export function loginErrorKey(field: keyof RegistryLogin): string {
  return `login.${field}`
}

/**
 * The composer's checks before any call, by error key: the type typed in,
 * each layout's required keys (as data[<key>], where the server puts them),
 * the login, the rows' keys. Row key errors are shown on the rows; here one
 * error on data says some need fixing.
 */
export function secretChecks(state: SecretState): Record<string, string> {
  const errors: Record<string, string> = {}
  const layout = layoutOf(state.type)
  if (state.other && !state.type.trim()) errors.type = 'Required'
  const value = (key: string) => state.own[key] ?? emptyValue()
  if (layout === 'tls') {
    for (const key of OWN_KEYS.tls) if (!hasValue(value(key))) errors[`data[${key}]`] = 'Required'
  } else if (layout === 'ssh-auth') {
    if (!hasValue(value('ssh-privatekey'))) errors['data[ssh-privatekey]'] = 'Required'
  } else if (layout === 'basic-auth') {
    if (!hasValue(value('username')) && !hasValue(value('password'))) errors['data[username]'] = 'Enter a username, a password or both'
  } else if (layout === 'dockerconfigjson') {
    for (const [field, error] of Object.entries(loginErrors(state.login))) errors[loginErrorKey(field as keyof RegistryLogin)] = error
  }
  for (const key of OWN_KEYS[layout]) {
    const own = value(key)
    const problem = own.binary ? null : textProblem(own.text)
    if (problem) errors[`data[${key}]`] ??= problem
  }
  if (rowErrors(state.rows, OWN_KEYS[layout]).size > 0) errors.data ??= 'Some rows below need fixing'
  return errors
}

/** A hint when a TLS value does not look like PEM (the API server does not check it). */
export function pemHint(value: DataValue, what: 'certificate' | 'key'): string | null {
  if (!hasValue(value)) return null
  const pem = what === 'certificate' ? /-----BEGIN CERTIFICATE-----/ : /-----BEGIN [A-Z ]*PRIVATE KEY-----/
  if (!value.binary && pem.test(value.text)) return null
  return what === 'certificate'
    ? 'This does not look like a PEM certificate (-----BEGIN CERTIFICATE-----); ingress controllers expect PEM.'
    : 'This does not look like a PEM private key (-----BEGIN … PRIVATE KEY-----); ingress controllers expect PEM.'
}
