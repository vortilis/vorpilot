/**
 * useSecretForm.ts — the state of the Secret create page: the shared form
 * state (useCreateDoc) and the composer's state (secretKinds.ts: the type,
 * its own keys, additional rows, a registry login) it writes into type,
 * stringData and data after every edit.
 *
 * The values live only in this page's memory: the preview masks every value
 * (Open in YAML does not: the user opens it on purpose), and nothing here
 * reaches a notification or the browser's storage. A server error names
 * data[<key>] whichever map holds the value (the server merges stringData
 * into data first), so every key is a target in that form. A type switch that
 * would drop what was entered asks first. Every root field has a field of
 * its own: the page has no Other fields.
 */
import { computed, shallowRef } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { clearErrorsUnder, writeValue } from '../createForm/formDoc'
import { getAt } from '../createForm/objectPath'
import { requiredSubdomainError } from '../createForm/objectNames'
import { MASK } from '../createForm/objectBuild'
import { MAX_DATA_BYTES, formatSize } from '../createForm/objectSize'
import { rowErrors, sentBytes, stringMap, valuesBytes, type DataRow, type DataValue } from '../createForm/dataRows'
import {
  OWN_KEYS, initialSecretState, layoutOf, loginErrorKey, secretChecks, secretData, secretHasContent, switchType,
  type RegistryLogin, type SecretState,
} from '../createForm/secretKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'

type Tab = 'main'

function maskValues(map: unknown): void {
  if (typeof map !== 'object' || map === null) return
  for (const key of Object.keys(map)) (map as Record<string, unknown>)[key] = MASK
}

export function useSecretForm(options: PageFormOptions) {
  const dialogs = useActionDialogsStore()
  const state = shallowRef<SecretState>(initialSecretState())
  const metadata: Record<string, unknown> = options.namespace ? { namespace: options.namespace } : {}

  const form = useCreateDoc<Tab>(
    {
      clusterId: options.clusterId, target: options.target, withSchema: false,
      initial: { apiVersion: 'v1', kind: 'Secret', metadata, type: 'Opaque' },
    },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => {
        const keys = [...OWN_KEYS[layout.value], ...state.value.rows.filter(row => row.key).map(row => row.key)]
        return [
          ...metaTargets<Tab>('main'),
          ...['type', 'immutable', 'data', 'stringData'].map(path => ({ path, tab: 'main' as const })),
          ...keys.flatMap(key => [`data[${key}]`, `stringData[${key}]`]).map(path => ({ path, tab: 'main' as const })),
        ]
      },
      nameError: () => requiredSubdomainError(doc),
      checks: () => {
        const errors = secretChecks(state.value)
        if (!errors.data && valueSize.value > MAX_DATA_BYTES) {
          errors.data = `The values total ${formatSize(valueSize.value)}: the limit is ${formatSize(MAX_DATA_BYTES)}.`
        }
        return errors
      },
      previewCopy: copy => {
        maskValues(copy.data)
        maskValues(copy.stringData)
      },
    }),
  )
  const { doc } = form

  const layout = computed(() => layoutOf(state.value.type))
  const maps = computed(() => [stringMap(getAt(doc.object, ['stringData'])), stringMap(getAt(doc.object, ['data']))] as const)
  /** The values' size as the API server counts it (its limit). */
  const valueSize = computed(() => valuesBytes(...maps.value))
  /** About what the values take in the request: the stricter of the two limits, shown on the page. */
  const sendSize = computed(() => sentBytes(...maps.value))

  /** Writes the state into the object; the errors it answers go (the type's only when the type changed). */
  function apply(next: SecretState): void {
    state.value = next
    const { stringData, data } = secretData(next)
    const type = next.type.trim() || undefined
    if (getAt(doc.object, ['type']) !== type) writeValue(doc, ['type'], type)
    writeValue(doc, ['stringData'], Object.keys(stringData).length > 0 ? stringData : undefined)
    writeValue(doc, ['data'], Object.keys(data).length > 0 ? data : undefined)
    clearErrorsUnder(doc, ['data'])
    clearErrorsUnder(doc, ['stringData'])
  }

  /** Switches the type; asks first when the switch would drop what was entered. */
  async function chooseType(type: string, other: boolean): Promise<void> {
    const current = state.value
    if (type === current.type && other === current.other) return
    const dropping = layoutOf(type) !== layoutOf(current.type) && secretHasContent(current)
    if (dropping) {
      const answer = await dialogs.confirm({
        title: 'Change the Secret type?',
        message: 'The keys and values entered for this type will be removed.',
        resourceNames: [`Secret ${String(getAt(doc.object, ['metadata', 'name']) ?? '') || '(unnamed)'}`],
        confirmLabel: 'Change',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    delete doc.errors.type
    apply(switchType(current, type, other))
  }

  function setOwn(key: string, value: DataValue): void {
    apply({ ...state.value, own: { ...state.value.own, [key]: value } })
  }

  function setRows(rows: DataRow[]): void {
    apply({ ...state.value, rows })
  }

  function setLogin(field: keyof RegistryLogin, value: string): void {
    delete doc.errors[loginErrorKey(field)]
    apply({ ...state.value, login: { ...state.value.login, [field]: value } })
  }

  const keyErrors = computed(() => rowErrors(state.value.rows, OWN_KEYS[layout.value]))

  /** A key's error from the server or the checks (data[<key>]). */
  function keyError(key: string): string | undefined {
    return doc.errors[`data[${key}]`] ?? doc.errors[`stringData[${key}]`]
  }

  return {
    ...form,
    state, layout, sendSize, keyErrors, keyError, chooseType, setOwn, setRows, setLogin,
    dirty: () => secretHasContent(state.value),
  }
}
