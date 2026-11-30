/**
 * useSchemaForm.ts — the part of the create dialog built from the kind's
 * OpenAPI schema: loading the schema, the value tree, its
 * edits and errors, and what it adds to the object.
 *
 * The schema is asked for when the dialog opens and lives with it: there is
 * no cache, so nothing to clear on an identity change or when the cluster
 * leaves. Closing the dialog aborts the request (gRPC-Web) or drops a late
 * answer (a Wails call cannot be aborted). An answer that comes while a create
 * runs is applied after it, if the dialog is still open. Any failure — an
 * older hub (Unimplemented), a kind without a usable schema, a limit — keeps
 * the short form as it is.
 *
 * The editor components get the edits through provide/inject, so the tree is
 * changed in one place and every edit can drop the errors it makes stale.
 */
import {
  computed, getCurrentInstance, onScopeDispose, provide, reactive, ref, shallowRef, type InjectionKey, type Ref,
} from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { parseSchemaSource, rootNode, type ArrayNode, type ObjectNode, type SchemaSource } from '../createForm/schemaModel'
import {
  addField, addItem, buildObject, childPath, clearErrorsAbove, clearErrorsUnder, freeRequiredPaths, initialRoot, pathForCause,
  removeField, removeItem, treePaths, validateTree,
  type ArrayValue, type ListValue, type MapValue, type ObjectValue, type ScalarValue, type TreeErrors,
} from '../createForm/schemaValues'
import type { KeyValue } from '../createForm/fieldModel'
import type { CreateResourceContext } from '../createForm/dialogContext'

export interface SchemaFormState {
  source: SchemaSource
  root: ObjectNode
  value: ObjectValue
}

/** The edits the editor components make; each drops the errors it makes stale. */
export interface SchemaEditor {
  source: () => SchemaSource
  errorAt: (path: string) => string | undefined
  setText: (value: ScalarValue, path: string, text: string) => void
  setRows: (value: MapValue, path: string, rows: KeyValue[]) => void
  setItems: (value: ListValue, path: string, items: string[]) => void
  addField: (node: ObjectNode, value: ObjectValue, path: string, name: string) => void
  removeField: (node: ObjectNode, value: ObjectValue, path: string, name: string) => void
  addItem: (node: ArrayNode, value: ArrayValue, path: string) => void
  removeItem: (value: ArrayValue, path: string, index: number) => void
}

export const SCHEMA_EDITOR: InjectionKey<SchemaEditor> = Symbol('schemaEditor')

export function useSchemaForm(context: CreateResourceContext, options: { enabled: boolean; busy: Ref<boolean> }) {
  const client = useScoutClient()
  const state = shallowRef<SchemaFormState | null>(null)
  const loading = ref(false)
  const errors = ref<TreeErrors>({})

  const controller = new AbortController()
  let pending: SchemaFormState | null = null
  onScopeDispose(() => controller.abort())

  async function load(): Promise<void> {
    const fetchSchema = client.getResourceSchema?.bind(client)
    if (!options.enabled || !fetchSchema) return
    const { group, version, kind } = context.target
    loading.value = true
    try {
      const response = await fetchSchema({ clusterId: context.clusterId, group, version, kind }, controller.signal)
      if (controller.signal.aborted) return
      const source = parseSchemaSource(response.schemaJson, response.definitionsJson)
      const root = source ? rootNode(source) : null
      if (!source || !root) return
      const next: SchemaFormState = { source, root, value: reactive(initialRoot(source, root)) }
      if (options.busy.value) pending = next
      else state.value = next
    } catch {
      // No schema: the short form stays.
    } finally {
      if (!controller.signal.aborted) loading.value = false
    }
  }

  /** Applies a schema that came during a create; called when the create ends. */
  function applyPending(): void {
    if (pending && !controller.signal.aborted) state.value = pending
    pending = null
  }

  /** An edit at path answers the errors on it and on the objects holding it; the rest stay. */
  function clearAt(path: string): void {
    const kept = clearErrorsAbove(errors.value, path)
    if (Object.keys(kept).length !== Object.keys(errors.value).length) errors.value = kept
  }

  const editor: SchemaEditor = {
    source: () => state.value!.source,
    errorAt: path => errors.value[path],
    setText(value, path, text) {
      value.text = text
      clearAt(path)
    },
    setRows(value, path, rows) {
      value.rows = rows
      clearAt(path)
    },
    setItems(value, path, items) {
      value.items = items
      clearAt(path)
    },
    addField(node, value, path, name) {
      addField(state.value!.source, node, value, name)
      clearAt(childPath(path, name))
    },
    removeField(node, value, path, name) {
      removeField(node, value, name)
      errors.value = clearErrorsUnder(errors.value, childPath(path, name))
    },
    addItem(node, value, path) {
      addItem(state.value!.source, node, value)
      clearAt(path)
    },
    removeItem(value, path, index) {
      removeItem(value, index)
      // Indexes after it shift: errors under the list no longer point anywhere.
      errors.value = clearErrorsUnder(errors.value, path)
    },
  }
  // The dialog's setup provides it; a bare effect scope (unit tests) has nothing to provide to.
  if (getCurrentInstance()) provide(SCHEMA_EDITOR, editor)

  /** Required nodes the form cannot edit: "Set in YAML". */
  const yamlOnly = computed(() => {
    const s = state.value
    return s ? freeRequiredPaths(s.source, s.root, s.value) : []
  })

  /** Runs the checks; true when the schema part has no errors. */
  function validate(): boolean {
    const s = state.value
    errors.value = s ? validateTree(s.source, s.root, s.value) : {}
    return Object.keys(errors.value).length === 0
  }

  /** The schema part of the object (root fields), or {} without a schema. */
  function build(mask: boolean): Record<string, unknown> {
    const s = state.value
    return (s && buildObject(s.source, s.root, s.value, mask)) ?? {}
  }

  /** Where server causes go, among the nodes on screen now (the paths are taken once per answer). */
  function causeMatcher(): (causePath: string) => string | null {
    const s = state.value
    if (!s) return () => null
    const paths = treePaths(s.source, s.root, s.value)
    return causePath => pathForCause(paths, causePath)
  }

  function setErrors(next: TreeErrors): void {
    errors.value = next
  }

  void load()

  return { state, loading, errors, editor, yamlOnly, validate, build, causeMatcher, setErrors, applyPending }
}
