/**
 * useCreateFlow.ts — creating one object from a create page's form: the
 * access answer for the chosen namespace, the
 * create itself (dry-run, then create, both in mode CREATE) and Open in YAML.
 * The form supplies its manifest, its checks and how it reads a refusal.
 *
 * One instance per form (the page is mounted while open), so nothing
 * outlives it. Leaving during the dry-run cancels the create: the real step
 * does not start. Leaving during the real step lets it finish and says how it
 * ended in a notification — a success names the object, a failure only says it
 * failed: the server's text can quote the values, and the notification history
 * is kept in localStorage. While the form is open, errors stay in it.
 *
 * Open in YAML hands the manifest to the Deploy editor through its session (the
 * state it restores on mount), with no template and no diff, so the editor
 * opens on exactly this text. A non-empty session is someone's unsaved work:
 * the user confirms replacing it first. The session is in memory only.
 */
import { computed, onScopeDispose, ref } from 'vue'
import { useRouter } from 'vue-router'
import { watchDebounced } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import { validateYamlSyntax } from '../utils/yamlValidation'
import type { CreateTarget } from '../createForm/createTargets'
import { deniedMessage, useCreateAccessCheck, type CreateAccess } from './useCreateAccess'

const ACCESS_CHECK_DELAY_MS = 400

export interface CreateSubject {
  kind: string
  name: string
  namespace: string
}

export interface CreateFlowOptions {
  clusterId: string
  target: CreateTarget
  /** The namespace chosen in the form ('' for a cluster-scoped kind). */
  namespace: () => string
  /** The object's name as typed. */
  name: () => string
  /** The manifest; mask: the preview's copy. */
  manifest: (mask: boolean) => string
  /** Runs the checks before any call; true when the form is valid. */
  validate: () => boolean
  /**
   * Reads one answer: true when the object was created (or the dry-run
   * passed); false after putting the refusal into the form's errors.
   */
  interpret: (response: ApplyManifestResponse, subject: CreateSubject) => boolean
  /** The object was created and the form is still open. */
  onCreated: (subject: CreateSubject) => void
  /** Called before leaving for Deploy (the page skips its leave question). */
  beforeOpenInYaml: () => void
  /** After every create attempt (a schema that came meanwhile is applied). */
  afterCreate?: () => void
}

export function useCreateFlow(options: CreateFlowOptions) {
  const client = useScoutClient()
  const router = useRouter()
  const notifications = useNotifications()
  const dialogs = useActionDialogsStore()
  const deploySession = useYamlEditorSessionStore()
  const access = useCreateAccessCheck()
  const { target } = options

  const generalErrors = ref<string[]>([])
  const busy = ref(false)
  /** The real (not dry-run) create is under way: leaving now cannot stop it. */
  const creating = ref(false)
  const createAccess = ref<CreateAccess>({ state: 'unknown', reason: '' })

  const namespace = computed(() => (target.namespaced ? options.namespace().trim() : ''))
  const deniedHint = computed(() =>
    createAccess.value.state === 'denied' ? deniedMessage(target.kind, namespace.value) : '')
  const canCreate = computed(() => !busy.value && createAccess.value.state !== 'denied')

  // The form unmounts when it closes; a create in flight checks this.
  let disposed = false
  onScopeDispose(() => { disposed = true })

  let question = 0
  async function checkAccess(ns: string): Promise<void> {
    const asked = ++question
    createAccess.value = { state: 'unknown', reason: '' }
    if (target.namespaced && !ns) return
    const answer = await access.check(options.clusterId, target, ns)
    if (asked === question) createAccess.value = answer
  }
  watchDebounced(namespace, ns => void checkAccess(ns), { debounce: ACCESS_CHECK_DELAY_MS })
  void checkAccess(namespace.value)

  /** Asks the access question again (after an identity change). */
  function recheckAccess(): void {
    access.clear()
    void checkAccess(namespace.value)
  }

  function failedAfterLeaving(subject: CreateSubject): void {
    notifications.error(`Creating ${subject.kind} ${subject.name} failed`, subject.namespace ? `in ${subject.namespace}` : undefined)
  }

  /** Validates, then dry-runs and creates. Returns whether the object was created. */
  async function create(): Promise<boolean> {
    if (busy.value) return false
    generalErrors.value = []
    if (!canCreate.value || !options.validate()) return false
    const apply = client.applyManifest?.bind(client)
    if (!apply) {
      generalErrors.value = ['Creating resources is not available in this app.']
      return false
    }
    busy.value = true
    const text = options.manifest(false)
    const subject: CreateSubject = { kind: target.kind, name: options.name().trim(), namespace: namespace.value }
    let realStep = false
    try {
      for (const dryRun of [true, false]) {
        // Left (Cancel, Esc, route change, cluster gone) while the dry-run ran:
        // the user cancelled — the real create never starts.
        if (!dryRun && disposed) return false
        realStep = !dryRun
        creating.value = realStep
        const response = await apply({ clusterId: options.clusterId, manifest: text, mode: 'CREATE', dryRun })
        if (!options.interpret(response, subject)) {
          if (disposed && realStep) failedAfterLeaving(subject)
          return false
        }
      }
      notifications.success(`Created ${subject.kind} ${subject.name}`, subject.namespace ? `in ${subject.namespace}` : undefined)
      if (!disposed) options.onCreated(subject)
      return true
    } catch (err) {
      if (disposed && realStep) failedAfterLeaving(subject)
      else generalErrors.value = [err instanceof Error ? err.message : String(err)]
      return false
    } finally {
      busy.value = false
      creating.value = false
      options.afterCreate?.()
    }
  }

  async function openInYaml(): Promise<void> {
    const pending = deploySession.get()
    if (pending && pending.editedManifest.trim()) {
      const answer = await dialogs.confirm({
        title: 'Replace the current manifest in Deploy?',
        message: 'The Deploy editor has content that was not deployed. It will be replaced by this manifest.',
        resourceNames: [`${target.kind} ${options.name().trim() || '(unnamed)'}`],
        confirmLabel: 'Replace',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    // Opened on purpose, so Secret values are not masked here.
    const text = options.manifest(false)
    deploySession.save({
      editedManifest: text,
      originalManifest: '',
      activeTemplateShortName: null,
      activeTemplateOriginalContent: '',
      showDiff: false,
      validationResult: validateYamlSyntax(text),
      savedAt: Date.now(),
    })
    options.beforeOpenInYaml()
    await router.push(`/c/${encodeURIComponent(options.clusterId)}/deploy`)
  }

  return { generalErrors, busy, creating, createAccess, deniedHint, canCreate, namespace, create, openInYaml, recheckAccess }
}
