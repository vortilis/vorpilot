/**
 * cidr.ts — the IP blocks of a NetworkPolicy as the form checks them: an IPv4
 * or IPv6 CIDR, whether an exception lies strictly inside its block (the API
 * server's ValidateIPBlock: inside it and with a longer prefix), and the hints
 * a block typed loosely gets. Pure.
 *
 * What is refused before any call: a bare address (no prefix length: the
 * server refuses it too; the hint names the /32 or /128 meant), a prefix out
 * of range, and leading zeros in an IPv4 address (read as decimal by some
 * parsers and as octal by others, so never what one means for sure). What
 * only gets a hint: bits set past the prefix ("10.1.2.3/16") — the server
 * takes the block and keeps only its network, which may not be what was meant.
 */

export interface Cidr {
  family: 4 | 6
  /** The address as typed (bits past the prefix included). */
  address: bigint
  prefix: number
}

export type CidrParse = { ok: true; cidr: Cidr } | { ok: false; error: string }

const bitsOf = (family: 4 | 6) => (family === 4 ? 32 : 128)

/** An IPv4 address, or what is wrong with it. */
function parseIPv4(text: string): bigint | string {
  const parts = text.split('.')
  if (parts.length !== 4 || parts.some(part => !/^\d{1,3}$/.test(part))) return 'Not an IP address'
  if (parts.some(part => part.length > 1 && part.startsWith('0'))) return 'No leading zeros in an IPv4 address'
  let value = 0n
  for (const part of parts) {
    const n = Number(part)
    if (n > 255) return 'Not an IP address'
    value = (value << 8n) | BigInt(n)
  }
  return value
}

/** An IPv6 address ("::" once, an IPv4 tail allowed, no zone), or what is wrong with it. */
function parseIPv6(text: string): bigint | string {
  if (text.includes('%')) return 'No zone in an address'
  const halves = text.split('::')
  if (halves.length > 2) return 'Not an IP address'
  const groups = (half: string): string[] => (half === '' ? [] : half.split(':'))
  const head = groups(halves[0])
  const tail = halves.length === 2 ? groups(halves[1]) : []
  const words: bigint[] = []
  const all = [...head, ...tail]
  // An IPv4 address may stand for the last two groups.
  const last = all[all.length - 1]
  let v4: bigint | null = null
  if (last?.includes('.')) {
    // Only at the very end: "1.2.3.4::" is no address.
    if (halves.length === 2 && tail.length === 0) return 'Not an IP address'
    const parsed = parseIPv4(last)
    if (typeof parsed === 'string') return parsed
    v4 = parsed
    if (tail.length > 0) tail.pop()
    else head.pop()
  }
  for (const group of [...head, ...tail]) {
    if (!/^[0-9a-fA-F]{1,4}$/.test(group)) return 'Not an IP address'
  }
  const explicit = head.length + tail.length + (v4 === null ? 0 : 2)
  if (halves.length === 1 ? explicit !== 8 : explicit > 7) return 'Not an IP address'
  const fill = 8 - explicit
  for (const group of head) words.push(BigInt(parseInt(group, 16)))
  for (let i = 0; i < fill; i++) words.push(0n)
  for (const group of tail) words.push(BigInt(parseInt(group, 16)))
  let value = 0n
  for (const word of words) value = (value << 16n) | word
  if (v4 !== null) value = (value << 32n) | v4
  return value
}

/** An address of either family, or what is wrong with it. */
export function parseIp(text: string): { family: 4 | 6; address: bigint } | string {
  const family = text.includes(':') ? 6 : 4
  const parsed = family === 4 ? parseIPv4(text) : parseIPv6(text)
  return typeof parsed === 'string' ? parsed : { family, address: parsed }
}

/** A CIDR as the form takes it (see the header). */
export function parseCidr(input: string): CidrParse {
  const text = input.trim()
  const slash = text.indexOf('/')
  if (slash < 0) {
    const ip = parseIp(text)
    if (typeof ip === 'string') return { ok: false, error: ip }
    return { ok: false, error: `Add a prefix length: ${text}/${bitsOf(ip.family)} for this one address` }
  }
  const ip = parseIp(text.slice(0, slash))
  if (typeof ip === 'string') return { ok: false, error: ip }
  const prefixText = text.slice(slash + 1)
  const max = bitsOf(ip.family)
  if (!/^(0|[1-9]\d{0,2})$/.test(prefixText) || Number(prefixText) > max) {
    return { ok: false, error: `The prefix length is 0 to ${max}` }
  }
  return { ok: true, cidr: { family: ip.family, address: ip.address, prefix: Number(prefixText) } }
}

function hostMask(cidr: Cidr): bigint {
  return (1n << BigInt(bitsOf(cidr.family) - cidr.prefix)) - 1n
}

/** The block's network address (bits past the prefix cleared). */
function network(cidr: Cidr): bigint {
  return cidr.address & ~hostMask(cidr)
}

/** Whether an exception lies strictly inside a block: the same family, inside it, a longer prefix. */
export function strictlyInside(except: Cidr, block: Cidr): boolean {
  if (except.family !== block.family || except.prefix <= block.prefix) return false
  return (network(except) & ~hostMask(block)) === network(block)
}

/** An address as text: dotted IPv4, IPv6 in its short form (RFC 5952). */
export function formatIp(family: 4 | 6, address: bigint): string {
  if (family === 4) return [24n, 16n, 8n, 0n].map(shift => String((address >> shift) & 255n)).join('.')
  const words = Array.from({ length: 8 }, (_, i) => Number((address >> BigInt(112 - i * 16)) & 0xffffn))
  // The longest run of two or more zero groups (the first of equal ones) becomes "::".
  let best = -1
  let bestLength = 1
  for (let i = 0; i < 8;) {
    if (words[i] !== 0) {
      i++
      continue
    }
    let j = i
    while (j < 8 && words[j] === 0) j++
    if (j - i > bestLength) {
      best = i
      bestLength = j - i
    }
    i = j
  }
  const hex = (list: number[]) => list.map(w => w.toString(16)).join(':')
  if (best < 0) return hex(words)
  return `${hex(words.slice(0, best))}::${hex(words.slice(best + bestLength))}`
}

/** A hint for a block with bits past its prefix: the network meant, or the one address. */
export function cidrHint(input: string): string | null {
  const parsed = parseCidr(input)
  if (!parsed.ok) return null
  const { cidr } = parsed
  if (network(cidr) === cidr.address) return null
  const net = formatIp(cidr.family, network(cidr))
  const one = formatIp(cidr.family, cidr.address)
  return `Did you mean ${net}/${cidr.prefix} or ${one}/${bitsOf(cidr.family)}?`
}

/** Whether a block is every address of its family (0.0.0.0/0, ::/0). */
export function isAnyAddress(input: string): boolean {
  const parsed = parseCidr(input)
  return parsed.ok && parsed.cidr.prefix === 0
}
