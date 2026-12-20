/**
 * useConfigMapForm.ts — the state of the ConfigMap create page: the shared
 * form state (useCreateDoc) and the data rows (dataRows.ts) it writes into
 * data (text) and binaryData (files the hub cannot send as text, base64).
 *
 * The rows live here, not in the editor, so the preview (which replaces the
 * editor) and the leave question see them. A server error on a key
 * (data[<key>], binaryData[<key>]) lands on its row; an edit of the rows
 * drops the errors under data and binaryData. Every root field has a field
 * of its own: the page has no Other fields, so no schema is asked for.
 */
import { computed, ref } from 'vue'
import { clearErrorsUnder, writeValue } from '../createForm/formDoc'
import { getAt } from '../createForm/objectPath'
import { requiredSubdomainError } from '../createForm/objectNames'
import { MAX_DATA_BYTES, formatSize } from '../createForm/objectSize'
import {
  rowErrors, rowsHaveContent, sentBytes, shortenForPreview, splitRows, stringMap, valuesBytes, type DataRow,
} from '../createForm/dataRows'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'

type Tab = 'main'

export function useConfigMapForm(options: PageFormOptions) {
  const rows = ref<DataRow[]>([])
  const metadata: Record<string, unknown> = options.namespace ? { namespace: options.namespace } : {}

  const form = useCreateDoc<Tab>(
    {
      clusterId: options.clusterId, target: options.target, withSchema: false,
      initial: { apiVersion: 'v1', kind: 'ConfigMap', metadata },
    },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [
        ...metaTargets<Tab>('main'),
        ...['data', 'binaryData', 'immutable'].map(path => ({ path, tab: 'main' as const })),
        ...rows.value.filter(row => row.key).map(row => ({ path: `${row.binary ? 'binaryData' : 'data'}[${row.key}]`, tab: 'main' as const })),
      ],
      nameError: () => requiredSubdomainError(doc),
      checks: () => {
        const errors: Record<string, string> = {}
        if (rowErrors(rows.value).size > 0) errors.data = 'Some rows below need fixing'
        else if (valueSize.value > MAX_DATA_BYTES) {
          errors.data = `The values total ${formatSize(valueSize.value)}: the limit is ${formatSize(MAX_DATA_BYTES)}.`
        }
        return errors
      },
      previewCopy: copy => {
        shortenForPreview(copy.data, false)
        shortenForPreview(copy.binaryData, true)
      },
    }),
  )
  const { doc } = form

  const maps = computed(() => [stringMap(getAt(doc.object, ['data'])), stringMap(getAt(doc.object, ['binaryData']))] as const)
  /** The values' size as the API server counts it (its limit). */
  const valueSize = computed(() => valuesBytes(...maps.value))
  /** About what the values take in the request: the stricter of the two limits, shown on the page. */
  const sendSize = computed(() => sentBytes(...maps.value))

  function setRows(next: DataRow[]): void {
    rows.value = next
    const { text, binary } = splitRows(next)
    writeValue(doc, ['data'], Object.keys(text).length > 0 ? text : undefined)
    writeValue(doc, ['binaryData'], Object.keys(binary).length > 0 ? binary : undefined)
    clearErrorsUnder(doc, ['data'])
    clearErrorsUnder(doc, ['binaryData'])
  }

  const keyErrors = computed(() => rowErrors(rows.value))

  /** A row's error: its own (shown at once), else the server's on its key. */
  function errorOf(row: DataRow): string | undefined {
    return keyErrors.value.get(row.id) ?? doc.errors[`${row.binary ? 'binaryData' : 'data'}[${row.key}]`]
  }

  return {
    ...form,
    rows, setRows, sendSize, errorOf,
    /** Rows the object does not show (no key yet) count as something entered. */
    dirty: () => rowsHaveContent(rows.value),
  }
}
