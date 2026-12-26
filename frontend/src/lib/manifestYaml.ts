/**
 * manifestYaml.ts — reading and writing a manifest the way Scout reads it.
 *
 * The `yaml` library follows YAML 1.2, Scout's sigs.k8s.io/yaml follows YAML
 * 1.1, and the two disagree on `yes`, `no`, `on`, `off`, `y`, `n`, `0644` and
 * `1_000`. A manifest the frontend re-serializes on its way to the cluster
 * changed meaning: the string "yes" lost its quotes and arrived as `true`,
 * and `defaultMode: 0400` arrived as the decimal 400.
 *
 * Read and write go together: writing 1.1 alone would quote a `hostNetwork:
 * yes` that a 1.2 read took for a string. Every text that is written back goes
 * through parseManifest / parseManifestDocument / parseAllManifests.
 *
 * Two tags differ from the library's 1.1 schema to match Scout. No timestamps
 * or sexagesimal numbers: `12:30:00` and dates stay strings. `0o7` is a number:
 * Scout reads it through Go's ParseInt.
 */
import {
  Document, parse, parseAllDocuments, parseDocument, visit,
  type DocumentOptions, type ParseOptions, type SchemaOptions, type Tags,
} from 'yaml'

const OPTIONS: ParseOptions & DocumentOptions & SchemaOptions = {
  version: '1.1',
  customTags: (tags: Tags): Tags => [
    ...tags.filter(tag => typeof tag === 'string' || (tag.format !== 'TIME' && tag.tag !== 'tag:yaml.org,2002:timestamp')),
    'intOct',
  ],
}

/**
 * The value of a single-document manifest. exactIntegers, for a text that is
 * written back: integers are bigint, as a number past 2^53 loses its last digits.
 */
export function parseManifest(text: string, { exactIntegers = false } = {}): unknown {
  return parse(text, { ...OPTIONS, intAsBigInt: exactIntegers })
}

/** Whether two single-document manifests hold the same values; comments, quotes and the order of keys aside. */
export function sameManifest(a: string, b: string): boolean {
  const sorted = (_: string, value: unknown) => (typeof value === 'object' && value !== null && !Array.isArray(value)
    ? Object.fromEntries(Object.entries(value).sort(([x], [y]) => (x < y ? -1 : 1)))
    : typeof value === 'bigint' ? String(value) : value)
  const values = (text: string) => JSON.stringify(parseManifest(text, { exactIntegers: true }), sorted)
  return values(a) === values(b)
}

/** One document of a manifest, for code that also reads its errors. */
export function parseManifestDocument(text: string) {
  return parseDocument(text, OPTIONS)
}

/** Every document of a manifest. */
export function parseAllManifests(text: string) {
  return parseAllDocuments(text, OPTIONS)
}

/**
 * Characters Scout reads right only escaped: it refuses DEL, the C1 controls,
 * U+FFFE, U+FFFF and, at some places of a file, a byte order mark; U+0085 and
 * the line and paragraph separators are line breaks to it.
 */
const ESCAPED = /[\u007F-\u009F\u2028\u2029\uFEFF\uFFFE\uFFFF]/g

/**
 * Text Scout reads right only from double quotes: with a character to escape;
 * and several lines with a tab before the first word, whose block it refuses,
 * or with no word at all, whose spaces it drops.
 */
function needsQuotes(text: string): boolean {
  return text.search(ESCAPED) >= 0 || (text.includes('\n') && /^\s*(?:\t|$)/.test(text))
}

/**
 * YAML for a manifest: every value reads back the same on Scout's side. The one
 * exception is half a surrogate pair, which is no character and has no UTF-8.
 *
 * Long text is never folded: the library moves line breaks when it folds a text
 * that starts with spaces, and cuts an emoji in two. Double quotes are written
 * as JSON: its own way turns a line of one space into a backslash.
 */
export function stringifyManifest(value: unknown): string {
  const doc = new Document(value, OPTIONS)
  visit(doc, {
    Scalar(_, node) {
      if (typeof node.value === 'string' && needsQuotes(node.value)) node.type = 'QUOTE_DOUBLE'
    },
  })
  // The library leaves these as they are; each is in double quotes now.
  return doc.toString({ lineWidth: 0, doubleQuotedAsJSON: true })
    .replace(ESCAPED, character => `\\u${character.charCodeAt(0).toString(16).toUpperCase().padStart(4, '0')}`)
}
