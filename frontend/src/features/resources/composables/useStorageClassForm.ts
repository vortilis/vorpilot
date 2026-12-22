/**
 * useStorageClassForm.ts — the state of the StorageClass create page: the
 * shared form state (useCreateDoc) with the class's rules over it
 * (storageClassKinds.ts), and what the cluster has: its CSI drivers and its
 * classes (name, provisioner, whether default), both read when the page
 * opens, for the provisioners offered, the classes to copy parameters from
 * and the default-class warning. A class's parameters are read when it is
 * copied (fresh, the class may have changed). The lists are silent: without
 * them any provisioner can still be typed.
 */
import { computed } from 'vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { objectName, requiredSubdomainError } from '../createForm/objectNames'
import { getAt } from '../createForm/objectPath'
import {
  PROVISIONER_PATH, STORAGE_CLASS_OWNED, classFacts, copySources, defaultClassNote, initialStorageClass, isDefaultClass, parametersOf,
  provisionerOptions, setParameters, storageClassChecks, storageClassTargets, type ClassFacts,
} from '../createForm/storageClassKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { useOneTimeList } from './useOneTimeList'
import { useObjectRead } from './useObjectRead'
import { MAX_NAMES } from './usePickerList'

type Tab = 'main'

export function useStorageClassForm(options: PageFormOptions) {
  const { clusterId } = options
  const dialogs = useActionDialogsStore()

  const form = useCreateDoc<Tab>(
    { clusterId, target: options.target, initial: initialStorageClass() },
    ({ doc }) => ({
      anchors: () => [{ path: [], owned: STORAGE_CLASS_OWNED, tab: 'main' }],
      handTargets: () => [...metaTargets<Tab>('main'), ...storageClassTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => storageClassChecks(doc),
    }),
  )
  const { doc } = form

  // Both kinds are cluster-scoped: the namespace ref is never read.
  const drivers = useOneTimeList<string>(
    clusterId, form.namespace,
    { resourceType: 'csidrivers', namespaced: false, pageSize: 200, max: MAX_NAMES, eager: true },
    item => {
      const name = (item.metadata as { name?: unknown } | undefined)?.name
      return typeof name === 'string' ? name : null
    },
  )
  const classes = useOneTimeList<ClassFacts>(
    clusterId, form.namespace,
    { resourceType: 'storageclasses', namespaced: false, pageSize: 200, max: MAX_NAMES, eager: true },
    classFacts,
  )
  const classesRead = computed(() => (classes.status.value === 'ready' ? classes.items.value : []))

  const offered = computed(() =>
    provisionerOptions(drivers.status.value === 'ready' ? drivers.items.value : [], classesRead.value))

  const provisioner = computed(() => {
    const value = getAt(doc.object, PROVISIONER_PATH)
    return typeof value === 'string' ? value.trim() : ''
  })
  const sources = computed(() => copySources(classesRead.value, provisioner.value))

  const parameterReads = useObjectRead<Record<string, string>>(
    clusterId, form.namespace, (_, object) => parametersOf(object), () => ({}), { namespaced: false },
  )

  /** Takes a class's parameters; asks first when some are entered. */
  async function copyFrom(name: string): Promise<void> {
    const entry = await parameterReads.load('storageclasses', name, { fresh: true })
    if (entry?.status !== 'ready') {
      form.generalErrors.value = [`The parameters of ${name} could not be read.`]
      return
    }
    if (Object.keys(parametersOf(doc.object)).length > 0) {
      const answer = await dialogs.confirm({
        title: `Replace the parameters with those of ${name}?`,
        message: 'The parameters entered here will be replaced.',
        resourceNames: [name],
        confirmLabel: 'Replace',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    form.generalErrors.value = []
    setParameters(doc, entry.value)
  }

  /** The default class now, or the warning of a second one; said only of a list read in full. */
  const defaultNote = computed(() => {
    const full = classes.status.value === 'ready' && !classes.truncated.value
    return defaultClassNote(full ? classes.items.value : null, objectName(doc).trim(), isDefaultClass(doc.object))
  })

  return { ...form, provisionerOptions: offered, sources, copyFrom, defaultNote }
}

export type StorageClassForm = ReturnType<typeof useStorageClassForm>
