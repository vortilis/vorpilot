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
  parse, parseAllDocuments, parseDocument, stringify,
  type DocumentOptions, type ParseOptions, type SchemaOptions, type Tags,
} from 'yaml'

const OPTIONS: ParseOptions & DocumentOptions & SchemaOptions = {
  version: '1.1',
  customTags: (tags: Tags): Tags => [
    ...tags.filter(tag => typeof tag === 'string' || (tag.format !== 'TIME' && tag.tag !== 'tag:yaml.org,2002:timestamp')),
    'intOct',
  ],
}

/** The value of a single-document manifest. */
export function parseManifest(text: string): unknown {
  return parse(text, OPTIONS)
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
 * YAML for a manifest: every value reads back the same on Scout's side.
 * `lineWidth: 0` keeps long strings on one line (the compare page diffs lines).
 */
export function stringifyManifest(value: unknown, extra: { lineWidth?: number } = {}): string {
  return stringify(value, { ...OPTIONS, ...extra })
}
