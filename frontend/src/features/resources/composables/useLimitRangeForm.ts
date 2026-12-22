/**
 * useLimitRangeForm.ts — the state of the LimitRange create page: the shared
 * form state (useCreateDoc, no schema: the table draws every field) with the
 * LimitRange's rules over it (limitRangeKinds.ts): the types in the list,
 * the example of what a container without resources gets, the warnings, and
 * the other LimitRanges of the namespace (read when it is chosen), whose
 * defaults may compete with these.
 */
import { computed } from 'vue'
import { addElement, removeElement } from '../createForm/formDoc'
import { othersHere, requiredSubdomainError } from '../createForm/objectNames'
import {
  LIMITS_PATH, LIMIT_TYPES, containerExample, initialLimitRange, itemsOf, limitCauseAlias, limitRangeChecks,
  limitRangeTargets, limitRangeWarnings, typeOf, type LimitType,
} from '../createForm/limitRangeKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useOneTimeList } from './useOneTimeList'
import { MAX_NAMES, nameOf } from './usePickerList'

type Tab = 'main'

export function useLimitRangeForm(options: PageFormOptions) {
  const form = useCreateDoc<Tab>(
    { clusterId: options.clusterId, target: options.target, initial: initialLimitRange(options.namespace), withSchema: false },
    ({ doc }) => ({
      anchors: () => [],
      handTargets: () => [...metaTargets<Tab>('main'), ...limitRangeTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => limitRangeChecks(doc),
      causeAlias: limitCauseAlias,
    }),
  )
  const { doc } = form

  const items = computed(() => itemsOf(doc.object).map((item, index) => ({ index, type: typeOf(item) })))
  /** The types not in the list yet (each type at most once). */
  const missingTypes = computed(() => LIMIT_TYPES.filter(spec => !items.value.some(item => item.type === spec.type)))

  const addType = (type: LimitType) => addElement(doc, LIMITS_PATH, { type })
  const removeType = (index: number) => removeElement(doc, LIMITS_PATH, index)

  const example = computed(() => {
    const container = itemsOf(doc.object).find(item => typeOf(item) === 'Container')
    return container ? containerExample(container) : null
  })
  const warnings = computed(() => limitRangeWarnings(doc.object))

  const others = useOneTimeList<string>(
    options.clusterId, form.namespace,
    { resourceType: 'limitranges', namespaced: true, pageSize: 200, max: MAX_NAMES, eager: true },
    nameOf,
  )
  const otherLimitRanges = computed(() => (others.status.value === 'ready'
    ? othersHere('LimitRanges', others.items.value, others.truncated.value, 'Their defaults may compete with these, and all their limits apply.')
    : ''))

  return { ...form, items, missingTypes, addType, removeType, example, warnings, otherLimitRanges }
}

export type LimitRangeForm = ReturnType<typeof useLimitRangeForm>
