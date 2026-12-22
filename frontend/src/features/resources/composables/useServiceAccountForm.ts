/**
 * useServiceAccountForm.ts — the state of the ServiceAccount create page: the
 * shared form state (useCreateDoc) with the account's rules over it
 * (serviceAccountKinds.ts), the pull Secrets of its namespace to pick from,
 * and the cloud of its identity: the one whose annotation the object holds,
 * else the one picked here, else the one the cluster's version names. The
 * cloud picked alone is no input (nothing reaches the object).
 */
import { computed, ref } from 'vue'
import { requiredSubdomainError } from '../createForm/objectNames'
import { addElement, removeElement } from '../createForm/formDoc'
import {
  PULL_SECRETS_PATH, SERVICE_ACCOUNT_OWNED, cloudInObject, guessCloud, initialServiceAccount, serviceAccountChecks,
  serviceAccountTargets, switchCloud, type Cloud,
} from '../createForm/serviceAccountKinds'
import { metaTargets, useCreateDoc, type PageFormOptions } from './useCreateDoc'
import { PICKERS, usePickerList } from './usePickerList'

type Tab = 'main'

export function useServiceAccountForm(options: PageFormOptions) {
  const form = useCreateDoc<Tab>(
    { clusterId: options.clusterId, target: options.target, initial: initialServiceAccount(options.namespace) },
    ({ doc }) => ({
      anchors: () => [{ path: [], owned: SERVICE_ACCOUNT_OWNED, tab: 'main' }],
      handTargets: () => [...metaTargets<Tab>('main'), ...serviceAccountTargets<Tab>(doc.object, 'main')],
      nameError: () => requiredSubdomainError(doc),
      checks: () => serviceAccountChecks(doc),
    }),
  )
  const { doc } = form

  const pullSecrets = usePickerList(options.clusterId, form.namespace, PICKERS.pullSecrets)

  const picked = ref<Cloud | null>(null)
  const cloud = computed<Cloud>(() => cloudInObject(doc.object) ?? picked.value ?? guessCloud(options.clusterVersion?.()))

  function chooseCloud(next: Cloud): void {
    if (next === cloud.value) return
    switchCloud(doc, cloud.value, next)
    picked.value = next
  }

  const addPullSecret = () => addElement(doc, PULL_SECRETS_PATH, {})
  const removePullSecret = (index: number) => removeElement(doc, PULL_SECRETS_PATH, index)

  return { ...form, pullSecrets, cloud, chooseCloud, addPullSecret, removePullSecret }
}

export type ServiceAccountForm = ReturnType<typeof useServiceAccountForm>
