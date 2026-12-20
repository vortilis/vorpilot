/**
 * useCreateDoc.ts — the state every create form shares: the
 * object being built (formDoc.ts), the kind's schema for "Other fields", the
 * checks before any call, where a server error lands and which tabs show one,
 * and the manifest. What differs by kind comes from its spec (CreateKindSpec):
 * where Other fields hang and what the hand-made sections own there, the
 * fields those sections draw, the name rules and the kind's own checks.
 *
 * One instance per form (the page is mounted while open), so the
 * object — Secret values included — and the schema live as long as the form.
 * The schema is asked for once; without it (an older hub, a failure) the
 * hand-made fields still work and Other fields are not offered.
 *
 * A form whose object starts from the schema (the generic page: the kind's
 * required fields) seeds the root fields the object does not hold yet when
 * the schema comes, and says which (onSeeded); a schema that comes while a
 * create runs is applied after it, so the object never changes under a create.
 */
import { computed, getCurrentInstance, onScopeDispose, provide, reactive, ref, shallowRef } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { stringifyManifest } from '@/lib/manifestYaml'
import { parseSchemaSource, rootNode, type ObjectNode, type SchemaSource } from '../createForm/schemaModel'
import { createDoc, invalidInputs, overlayInvalidDrafts, type FormDoc } from '../createForm/formDoc'
import { cloneObject, maskPaths, pruneObject, type KeepEmpty } from '../createForm/objectBuild'
import { getAt, longestCovering, toFieldPath, type Path } from '../createForm/objectPath'
import {
  freeRequiredPaths, initialObject, nodeAt, pathsOnScreen, requiredErrors, schemaKeep, secretPaths, type Owned,
} from '../createForm/schemaView'
import { FORM_DOC } from '../createForm/formDocContext'
import { readCreateAnswer } from '../createForm/createResult'
import { isChosenVariant } from '../createForm/variants'
import { manifestSizeError } from '../createForm/objectSize'
import { META_FIELDS } from '../createForm/objectNames'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import type { CreateTarget } from '../createForm/createTargets'
import type { CreateSubject } from './useCreateFlow'

export interface CreateSchema {
  source: SchemaSource
  root: ObjectNode
}

/** Where Other fields hang: a point of the object, what the hand-made sections own there, its tab. */
export interface DocAnchor<Tab extends string> {
  path: Path
  owned?: Owned
  tab: Tab
}

/** A field, row or list a hand-made section draws (field path text), and its tab. */
export interface DocTarget<Tab extends string> {
  path: string
  tab: Tab
}

/** What a kind adds to the shared form. Called lazily: at a check, a server answer or a render. */
export interface CreateKindSpec<Tab extends string> {
  /** The anchors of Other fields (with a schema). */
  anchors(): DocAnchor<Tab>[]
  /** Every field, row and list the hand-made sections draw, the anchors' own paths included. */
  handTargets(): DocTarget<Tab>[]
  /** What is wrong with the object's name, or null. */
  nameError(): string | null
  /** The kind's checks, by field path; they run after the typed-text checks, the first error per field wins. */
  checks?(): Record<string, string>
  /** Changes the preview's copy (masks Secret values, shortens long ones); the schema's password fields are masked anyway. */
  previewCopy?(copy: Record<string, unknown>): void
  /** Empty objects and lists that stay, besides chosen variants and what the schema requires. */
  keep?: KeepEmpty
  /** A server cause path spelled apart from the object's path, rewritten to it before it lands. */
  causeAlias?(causePath: string): string
  /**
   * A refusal's general errors as the kind says them (an RBAC escalation in
   * plain text); it may move one onto a field by adding to errors (changed in
   * place). Returns the general errors left.
   */
  refusal?(general: string[], errors: Record<string, string>): string[]
}

export interface CreateDocOptions {
  clusterId: string
  target: CreateTarget
  /** The object the form starts with. */
  initial: Record<string, unknown>
  /** Seed the root fields the schema requires (and spec) when it comes. */
  seedFromSchema?: boolean
  /** A create is under way: a schema that comes now waits (seedFromSchema). */
  busy?: () => boolean
  /** The root fields just seeded from the schema, as written into the object (seedFromSchema). */
  onSeeded?: (fields: Record<string, unknown>) => void
  /** false: the kind has no Other fields, so its schema is not asked for. */
  withSchema?: boolean
}

/** The object's metadata fields the forms draw (name, namespace, labels, annotations), with the tab they are on. */
export function metaTargets<Tab extends string>(tab: Tab): DocTarget<Tab>[] {
  return META_FIELDS.map(path => ({ path, tab }))
}

/** What a page's form starts from (every page kind but the workloads, which have their own). */
export interface PageFormOptions {
  clusterId: string
  target: CreateTarget
  namespace: string
  /** The cluster's Kubernetes version ("v1.36.1"), when known: rules that changed between versions. */
  clusterVersion?: () => string | undefined
}

/** The shared state a kind's spec is built over. */
export interface CreateDocCore {
  doc: FormDoc
  schema: { readonly value: CreateSchema | null }
}

export function useCreateDoc<Tab extends string>(
  options: CreateDocOptions, makeSpec: (core: CreateDocCore) => CreateKindSpec<Tab>,
) {
  const client = useScoutClient()
  const { target } = options
  const doc: FormDoc = reactive(createDoc(options.initial)) as FormDoc
  const generalErrors = ref<string[]>([])

  // ─── the schema ───────────────────────────────────────────────────────────
  const schema = shallowRef<CreateSchema | null>(null)
  const schemaLoading = ref(false)
  const controller = new AbortController()
  let pending: CreateSchema | null = null
  onScopeDispose(() => controller.abort())

  function apply(next: CreateSchema): void {
    if (options.seedFromSchema) {
      const seeded: Record<string, unknown> = {}
      for (const [name, value] of Object.entries(initialObject(next.source, next.root, ['spec']))) {
        if (doc.object[name] !== undefined) continue
        doc.object[name] = value
        // A copy: a report that waits (before the page binds) must not follow later edits.
        seeded[name] = cloneObject(value)
      }
      if (Object.keys(seeded).length > 0) options.onSeeded?.(seeded)
    }
    schema.value = next
  }

  async function loadSchema(): Promise<void> {
    const fetchSchema = client.getResourceSchema?.bind(client)
    if (!fetchSchema) return
    schemaLoading.value = true
    try {
      const response = await fetchSchema(
        { clusterId: options.clusterId, group: target.group, version: target.version, kind: target.kind }, controller.signal,
      )
      if (controller.signal.aborted) return
      const source = parseSchemaSource(response.schemaJson, response.definitionsJson)
      const root = source ? rootNode(source) : null
      if (!source || !root) return
      if (options.busy?.()) pending = { source, root }
      else apply({ source, root })
    } catch {
      // No schema: the hand-made fields stay; Other fields are not offered.
    } finally {
      if (!controller.signal.aborted) schemaLoading.value = false
    }
  }

  /** Applies a schema that came during a create; called when the create ends. */
  function applyPendingSchema(): void {
    if (pending && !controller.signal.aborted) apply(pending)
    pending = null
  }

  // A bare effect scope (unit tests) has no component to provide to.
  if (getCurrentInstance()) provide(FORM_DOC, { doc, source: () => schema.value?.source ?? null })

  const spec = makeSpec({ doc, schema })

  // ─── where things are ─────────────────────────────────────────────────────
  /** Every field path on screen with its tab: the hand-made ones and, with a schema, the Other fields. */
  function targets(): DocTarget<Tab>[] {
    const all = spec.handTargets()
    const s = schema.value
    if (!s) return all
    for (const anchor of spec.anchors()) {
      const node = nodeAt(s.source, s.root, anchor.path)
      if (node?.kind !== 'object') continue
      for (const path of pathsOnScreen(s.source, node, doc, anchor.path, anchor.owned)) all.push({ path, tab: anchor.tab })
    }
    return all
  }

  /** The tabs that hold an error now. */
  const tabsWithErrors = computed(() => {
    const keys = Object.keys(doc.errors)
    const tabs = new Set<Tab>()
    if (keys.length === 0) return tabs
    const all = targets()
    for (const key of keys) {
      // The longest path that covers the cause; a later target wins a tie.
      const found = longestCovering(all, key)
      if (found) tabs.add(found.tab)
    }
    return tabs
  })

  /** Required fields of Other fields the form cannot edit: "Set in YAML". */
  const yamlOnly = computed(() => {
    const s = schema.value
    if (!s) return []
    return spec.anchors().flatMap(anchor => {
      const node = nodeAt(s.source, s.root, anchor.path)
      return node?.kind === 'object' ? freeRequiredPaths(s.source, node, doc, anchor.path, anchor.owned) : []
    })
  })

  // ─── checks ───────────────────────────────────────────────────────────────
  function setErrors(next: Record<string, string>): void {
    for (const key of Object.keys(doc.errors)) delete doc.errors[key]
    Object.assign(doc.errors, next)
  }

  /**
   * The checks before any call: the name, the namespace, what the user typed,
   * the kind's checks, the schema's required fields — then the size of the
   * whole manifest, which only counts once the fields are right.
   */
  function validate(): boolean {
    const errors: Record<string, string> = {}
    const name = spec.nameError()
    if (name) errors['metadata.name'] = name
    if (target.namespaced && !String(getAt(doc.object, ['metadata', 'namespace']) ?? '').trim()) {
      errors['metadata.namespace'] = 'Required'
    }
    // What was typed wrong first: an invalid number leaves its field empty, and
    // "Must be a whole number" says more than "Required".
    for (const { path, error } of invalidInputs(doc)) errors[toFieldPath(path)] ??= error
    for (const [path, error] of Object.entries(spec.checks?.() ?? {})) errors[path] ??= error
    const s = schema.value
    if (s) {
      for (const anchor of spec.anchors()) {
        const node = nodeAt(s.source, s.root, anchor.path)
        if (node?.kind !== 'object') continue
        for (const [path, error] of Object.entries(requiredErrors(s.source, node, doc, anchor.path, anchor.owned))) {
          errors[path] ??= error
        }
      }
    }
    setErrors(errors)
    generalErrors.value = []
    if (Object.keys(errors).length > 0) return false
    const tooLarge = manifestSizeError(manifest(false))
    if (tooLarge) generalErrors.value = [tooLarge]
    return !tooLarge
  }

  /** Reads one answer of a create into the form; true when it passed. */
  function interpret(response: ApplyManifestResponse, subject: CreateSubject): boolean {
    const all = targets()
    const answer = readCreateAnswer(
      response, subject, causePath => longestCovering(all, causePath)?.path ?? null, spec.causeAlias?.bind(spec),
    )
    if (answer.ok) return true
    const general = spec.refusal ? spec.refusal(answer.general, answer.errors) : answer.general
    setErrors(answer.errors)
    generalErrors.value = general
    return false
  }

  // ─── the manifest ─────────────────────────────────────────────────────────
  /** A chosen variant stays even empty (emptyDir: {}, an env var's source); so does what the schema or the kind keeps. */
  const keep: KeepEmpty = (path, value) => {
    if (isChosenVariant(path) || spec.keep?.(path, value)) return true
    const s = schema.value
    return s ? schemaKeep(s.source, s.root)(path, value) : false
  }

  /** The schema's password fields under the anchors. */
  function schemaSecrets(): Path[] {
    const s = schema.value
    if (!s) return []
    return spec.anchors().flatMap(anchor => {
      const node = nodeAt(s.source, s.root, anchor.path)
      return node?.kind === 'object' ? secretPaths(s.source, node, doc, anchor.path, anchor.owned) : []
    })
  }

  /**
   * The object as YAML; text the checks refused is written as typed (Open in
   * YAML). mask: the preview's copy, with secret values masked.
   */
  function manifest(mask = false): string {
    const copy = cloneObject(doc.object)
    overlayInvalidDrafts(doc, copy)
    const pruned = pruneObject(copy, keep)
    if (mask) {
      maskPaths(pruned, schemaSecrets())
      spec.previewCopy?.(pruned)
    }
    // No folding: a long value (a key from a file) stays one line, as typed.
    return stringifyManifest(pruned, { lineWidth: 0 })
  }

  const namespace = computed(() => String(getAt(doc.object, ['metadata', 'namespace']) ?? ''))

  if (options.withSchema !== false) void loadSchema()

  return {
    doc, generalErrors, schema, schemaLoading, tabsWithErrors, yamlOnly, namespace,
    validate, interpret, manifest, setErrors, applyPendingSchema,
  }
}
