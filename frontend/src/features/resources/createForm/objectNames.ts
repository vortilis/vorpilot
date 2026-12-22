/**
 * objectNames.ts — the object's name and metadata in the create forms: the
 * name rules checked before any call — the widest (a DNS subdomain: most
 * kinds) and the narrow one (a DNS label: names that also become a
 * container's name or a label value), a Service's name by cluster version,
 * an Ingress host, a port name — and the metadata fields' paths. Pure.
 */
import { getAt } from './objectPath'
import type { FormDoc } from './formDoc'

/** The metadata fields the forms draw, as field paths: where a server error on them lands. */
export const META_FIELDS: readonly string[] = ['metadata', 'metadata.name', 'metadata.namespace', 'metadata.labels', 'metadata.annotations']

const LABEL = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/
// Labels joined by dots, as the API server's IsDNS1123Subdomain: "a..b" and "a.-b" are not names.
const SUBDOMAIN = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/
// IANA_SVC_NAME, as IsValidPortName: lowercase letters, digits and "-", a letter somewhere, no "--".
const PORT_NAME = /^[-a-z0-9]+$/

/** The object's name as it is now ('' when unset). */
export function objectName(doc: FormDoc): string {
  const name = getAt(doc.object, ['metadata', 'name'])
  return typeof name === 'string' ? name : ''
}

/** What is wrong with a name as a DNS label (63, no dots), or null. */
export function labelNameError(name: string): string | null {
  if (name.length > 63) return 'At most 63 characters'
  if (!LABEL.test(name)) return 'Lowercase letters, digits and "-"; starts and ends with a letter or digit'
  return null
}

/** What is wrong with a name as a DNS subdomain (253, dots allowed), or null. */
export function subdomainNameError(name: string): string | null {
  if (name.length > 253) return 'At most 253 characters'
  if (!SUBDOMAIN.test(name)) return 'Lowercase letters, digits, "-" and "."; starts and ends with a letter or digit'
  return null
}

/** Service names relaxed to DNS labels from this minor (RelaxedServiceNameValidation on by default; GA in 1.37). */
export const RELAXED_SERVICE_NAME_MINOR = 36

/** Whether a text looks like an IPv4 address (a hint, not the server's parse). */
export function looksLikeIPv4(text: string): boolean {
  return /^\d{1,3}(\.\d{1,3}){3}$/.test(text)
}

/**
 * A host name as Ingress takes it: a DNS subdomain, or "*." and one; no port.
 * A rule's host may not be an IP; a TLS host may (ipAllowed): the server does
 * not check that there.
 */
export function hostNameError(host: string, ipAllowed = false): string | null {
  if (!ipAllowed && (looksLikeIPv4(host) || host.includes(':'))) return 'Must be a DNS name, not an IP address or a port'
  const name = host.startsWith('*.') ? host.slice(2) : host
  if (name.includes('*')) return 'A wildcard is allowed only as the first label ("*.example.com")'
  return subdomainNameError(name)
}

/** What is wrong with a port name (IANA_SVC_NAME: a container's or a Service's named port), or null. */
export function portNameError(name: string): string | null {
  if (name.length > 15) return 'At most 15 characters'
  if (!PORT_NAME.test(name)) return 'Lowercase letters, digits and "-"'
  if (!/[a-z]/.test(name)) return 'Needs at least one letter'
  if (name.startsWith('-') || name.endsWith('-') || name.includes('--')) return 'No "-" at the start or end, no "--"'
  return null
}

/**
 * A Service's name: a DNS label from 1.36 (RelaxedServiceNameValidation, on
 * by default from 1.36, GA in 1.37); before, it must also start with a letter
 * (DNS-1035). An unknown version counts as older.
 */
export function serviceNameError(name: string, relaxed: boolean): string | null {
  const label = labelNameError(name)
  if (label) return label
  if (!relaxed && !/^[a-z]/.test(name)) return 'Must start with a letter on this cluster version'
  return null
}

/**
 * A name made from another object's ("web" → "web-policy"): cut to fit a DNS
 * subdomain's 253 characters, never ending in "-" or "." where it was cut.
 */
export function derivedName(base: string, suffix: string): string {
  const room = 253 - suffix.length - 1
  const head = base.length > room ? base.slice(0, room).replace(/[-.]+$/, '') : base
  return `${head}-${suffix}`
}

/** "Other quotas here: a, b. All of them apply." — the other objects of a kind in the namespace, or ''. */
export function othersHere(what: string, names: readonly string[], truncated: boolean, tail: string): string {
  if (names.length === 0) return ''
  return `Other ${what} here: ${names.join(', ')}${truncated ? ' and more' : ''}. ${tail}`
}

/** The check of a name most kinds take: required, a DNS subdomain. */
export function requiredSubdomainError(doc: FormDoc): string | null {
  const name = objectName(doc).trim()
  return name ? subdomainNameError(name) : 'Required'
}
