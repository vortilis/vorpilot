/**
 * useCreateResourceForm.ts — the state and actions of the create dialog
 * values, checks, the access answer for the chosen namespace, the
 * create itself (dry-run, then create, both in mode CREATE) and Open in YAML.
 *
 * One instance per dialog opening (the dialog is mounted while open), so the
 * values — Secret data included — live only as long as the dialog and are gone
 * when it closes. Closing it during the dry-run cancels the create: the real
 * step does not start. Errors stay in the dialog; only a success becomes a
 * notification, and it names the object, never a value.
 *
 * Open in YAML hands the manifest to the Deploy editor through its session (the
 * state it restores on mount), with no template and no diff, so the editor
 * opens on exactly this text. A non-empty session is someone's unsaved work:
 * the user confirms replacing it first. The session is in memory only.
 *
 * A kind without a curated form gets the short form at once and, when the
 * cluster's schema arrives, the fields built from it below the metadata
 * (useSchemaForm, stage 2); what was typed meanwhile is kept.
 */
import { computed, onScopeDispose, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { watchDebounced } from '@vueuse/core'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import { validateYamlSyntax } from '../utils/yamlValidation'
import { formFor } from '../createForm/curatedForms'
import { buildManifest, validateForm, type FieldErrors } from '../createForm/buildManifest'
import { interpretCreateResponse } from '../createForm/createResult'
import { initialValues, type FieldValue } from '../createForm/fieldModel'
import type { CreateResourceContext } from '../createForm/dialogContext'
import { deniedMessage, useCreateAccessCheck, type CreateAccess } from './useCreateAccess'
import { useSchemaForm } from './useSchemaForm'

const ACCESS_CHECK_DELAY_MS = 400

export function useCreateResourceForm(context: CreateResourceContext, close: () => void) {
  const client = useScoutClient()
  const router = useRouter()
  const notifications = useNotifications()
  const dialogs = useActionDialogsStore()
  const deploySession = useYamlEditorSessionStore()
  const access = useCreateAccessCheck()

  const { target } = context
  const form = formFor(target)
  const values = reactive(initialValues(form))
  if (target.namespaced) values.namespace = context.namespace ?? ''

  const fieldErrors = ref<FieldErrors>({})
  const generalErrors = ref<string[]>([])
  const showPreview = ref(false)
  const busy = ref(false)
  const createAccess = ref<CreateAccess>({ state: 'unknown', reason: '' })
  const schema = useSchemaForm(context, { enabled: !form.curated, busy })

  /** The manifest: metadata from the fields, the rest from the schema part. */
  function manifest(mask: boolean): string {
    return buildManifest(form, target, values, { mask, extra: schema.build(mask) })
  }

  const namespace = computed(() => (target.namespaced ? String(values.namespace ?? '').trim() : ''))
  const preview = computed(() => (showPreview.value ? manifest(true) : ''))
  const deniedHint = computed(() =>
    createAccess.value.state === 'denied' ? deniedMessage(target.kind, namespace.value) : '')
  const canCreate = computed(() => !busy.value && createAccess.value.state !== 'denied')

  // The dialog unmounts when it closes; a create in flight checks this before
  // its real (non-dry-run) step.
  let disposed = false
  onScopeDispose(() => { disposed = true })

  let question = 0
  async function checkAccess(ns: string): Promise<void> {
    const asked = ++question
    createAccess.value = { state: 'unknown', reason: '' }
    if (target.namespaced && !ns) return
    const answer = await access.check(context.clusterId, target, ns)
    if (asked === question) createAccess.value = answer
  }
  watchDebounced(namespace, ns => void checkAccess(ns), { debounce: ACCESS_CHECK_DELAY_MS })
  void checkAccess(namespace.value)

  /** Sets a field; the field the user edits loses its error, the others keep theirs. */
  function setValue(key: string, value: FieldValue): void {
    values[key] = value
    if (fieldErrors.value[key]) {
      const { [key]: _edited, ...rest } = fieldErrors.value
      fieldErrors.value = rest
    }
  }

  function checkValues(): boolean {
    fieldErrors.value = validateForm(form, values)
    generalErrors.value = []
    const schemaValid = schema.validate()
    return Object.keys(fieldErrors.value).length === 0 && schemaValid
  }

  function togglePreview(): void {
    if (showPreview.value || checkValues()) showPreview.value = !showPreview.value
  }

  async function create(): Promise<void> {
    if (busy.value) return
    if (!canCreate.value || !checkValues()) {
      showPreview.value = false
      return
    }
    const apply = client.applyManifest?.bind(client)
    if (!apply) {
      generalErrors.value = ['Creating resources is not available in this app.']
      return
    }
    busy.value = true
    const text = manifest(false)
    const subject = { kind: target.kind, name: String(values.name).trim(), namespace: namespace.value }
    try {
      for (const dryRun of [true, false]) {
        // Closed (Cancel, Esc, route change, cluster gone) while the dry-run ran:
        // the user cancelled — the real create never starts.
        if (!dryRun && disposed) return
        const response = await apply({ clusterId: context.clusterId, manifest: text, mode: 'CREATE', dryRun })
        const outcome = interpretCreateResponse(response, form, subject, schema.causeMatcher())
        if (!outcome.ok) {
          fieldErrors.value = outcome.fieldErrors
          schema.setErrors(outcome.schemaErrors)
          generalErrors.value = outcome.general
          if (Object.keys(outcome.fieldErrors).length > 0 || Object.keys(outcome.schemaErrors).length > 0) {
            showPreview.value = false
          }
          return
        }
      }
      notifications.success(`Created ${target.kind} ${subject.name}`, subject.namespace ? `in ${subject.namespace}` : undefined)
      close()
    } catch (err) {
      generalErrors.value = [err instanceof Error ? err.message : String(err)]
    } finally {
      busy.value = false
      schema.applyPending()
    }
  }

  async function openInYaml(): Promise<void> {
    const pending = deploySession.get()
    if (pending && pending.editedManifest.trim()) {
      const answer = await dialogs.confirm({
        title: 'Replace the current manifest in Deploy?',
        message: 'The Deploy editor has content that was not deployed. It will be replaced by this manifest.',
        resourceNames: [`${target.kind} ${String(values.name).trim() || '(unnamed)'}`],
        confirmLabel: 'Replace',
        warning: true,
      })
      if (answer !== 'confirm') return
    }
    // Opened on purpose, so Secret values are not masked here.
    const text = manifest(false)
    deploySession.save({
      editedManifest: text,
      originalManifest: '',
      activeTemplateShortName: null,
      activeTemplateOriginalContent: '',
      showDiff: false,
      validationResult: validateYamlSyntax(text),
      savedAt: Date.now(),
    })
    close()
    await router.push(`/c/${encodeURIComponent(context.clusterId)}/deploy`)
  }

  return {
    form, values, fieldErrors, generalErrors, showPreview, preview, busy,
    deniedHint, canCreate, setValue, togglePreview, create, openInYaml,
    schemaState: schema.state, schemaLoading: schema.loading, schemaErrors: schema.errors, yamlOnly: schema.yamlOnly,
  }
}
