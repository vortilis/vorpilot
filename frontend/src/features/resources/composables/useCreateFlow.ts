/**
 * useCreateFlow.ts — creating a create page's object (and what the form makes
 * after it): the access answer for the chosen namespace (useAccessAnswer),
 * the create itself (dry-run, then create, both in mode CREATE) and Open in
 * YAML. The form supplies its manifest, its checks and how it reads a refusal.
 *
 * One instance per form (the page is mounted while open), so nothing
 * outlives it. Leaving during the dry-run cancels the create: the real step
 * does not start. Leaving during the real step lets it finish and says how it
 * ended in a notification — a success names the object, a failure only says it
 * failed: the server's text can quote the values, and the notification history
 * is kept in localStorage. While the form is open, errors stay in it.
 *
 * A form may make more objects after its own (dependents.ts: a Namespace's
 * NetworkPolicies). They are fixed when Create is pressed, together with the
 * object's manifest, and go in a second call only once the object is CREATED;
 * the dry-run and the first call hold the object alone. Once it is created the
 * page always moves on to it and says so; how the dependents went is said only
 * in notifications, never in the form. Leaving never skips the second call,
 * and busy and creating hold until it ends (settled() says when; the page's
 * reload question waits for it). A form may also block Create with a reason
 * of its own (blocked): Cmd+Enter is blocked too, Preview and Open in YAML
 * are not.
 *
 * Open in YAML hands the manifest — the dependents included, as they are at
 * the click — to the Deploy editor through its session (the state it
 * restores on mount), with no template and no diff, so the editor opens on
 * exactly this text. A non-empty session is someone's unsaved work: the user
 * confirms replacing it first. A form may ask its own question first
 * (confirmOpenInYaml); the button and Create wait for it, a second click
 * meanwhile does nothing, and leaving meanwhile ends it. A dependent without
 * a namespace never goes to Deploy, which would fill in the sidebar's. The
 * session is in memory only.
 *
 * The API server's warnings (lib/applyWarnings.ts). Order of one press:
 * dry-run → interpret → stop? → left? → the real create. A dry-run that passes
 * with warnings stops before the create: the form shows them (clusterWarnings)
 * and the button — Cmd+Enter too — becomes Create anyway (acknowledged), for
 * as long as the form holds exactly that text. Pressing it dry-runs again and
 * creates, whatever that dry-run warns now: no second question for the same
 * text. Another text drops them (an edit back to the old text does not bring
 * them back) and asks again. A refusal, an exception and a success clear
 * the warnings (a refusal's error says enough). What the press drew beyond the
 * warnings the user saw — the second dry-run, the create, the second call —
 * goes to a notice (useApplyWarningsNotice), queued before onCreated so it
 * survives the navigation and waits for an open leave question; a create that
 * fails queues it too. The server's text is shown only in the form and in that
 * notice, which is modal and kept nowhere: never a notification.
 *
 * The generic page applies a schema that came during the create in
 * afterCreate. That can change the text, which hides the warnings: the next
 * press dry-runs and shows them again. Accepted.
 */
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useScoutClient } from '@/services/scoutClient'
import { useNotifications } from '@/composables/useNotifications'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useYamlEditorSessionStore } from '@/stores/yamlEditorSessionStore'
import type { ApplyManifestResponse } from '@/services/adapters/types'
import {
  CREATE_WARNED_TITLE, NO_WARNINGS, applyWarnings, groupWarnings, hasWarnings, mergeWarnings, type ApplyWarnings,
} from '@/lib/applyWarnings'
import { useApplyWarningsNotice } from '@/composables/useApplyWarningsNotice'
import { validateYamlSyntax } from '../utils/yamlValidation'
import type { CreateTarget } from '../createForm/createTargets'
import {
  allFailed, dependentsManifest, dependentsReport, readDependents, strayDependents, withDependents,
  type Dependents, type DependentsAnswer, type DependentsReport,
} from '../createForm/dependents'
import { deniedMessage, useAccessAnswer } from './useCreateAccess'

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
  /** The objects made after this one, in a second call (null or none: no second call). */
  dependents?: () => Dependents | null
  /** Why Create is blocked now ('' when it is not). */
  blocked?: () => string
  /** Asked before Open in YAML, with the dependents it would carry (fixed at the click); false stays on the page. */
  confirmOpenInYaml?: (dependents: Dependents | null) => Promise<boolean>
}

export function useCreateFlow(options: CreateFlowOptions) {
  const client = useScoutClient()
  const router = useRouter()
  const notifications = useNotifications()
  const dialogs = useActionDialogsStore()
  const deploySession = useYamlEditorSessionStore()
  const warningsNotice = useApplyWarningsNotice()
  const { target } = options

  const generalErrors = ref<string[]>([])
  const busy = ref(false)
  /** The real (not dry-run) create is under way: leaving now cannot stop it. */
  const creating = ref(false)
  /** The dependents fixed by the create under way (null: none, or no create). */
  const pending = shallowRef<Dependents | null>(null)
  /** The object exists; its dependents are being created. */
  const creatingDependents = ref(false)
  /** Open in YAML is asking the form's question: the button waits, and so does Create. */
  const opening = ref(false)
  let running: Promise<boolean> | null = null

  const namespace = computed(() => (target.namespaced ? options.namespace().trim() : ''))

  // The form unmounts when it closes; a create in flight checks this.
  let disposed = false
  onScopeDispose(() => { disposed = true })

  const access = useAccessAnswer(options.clusterId, target, () => namespace.value, () => !target.namespaced || Boolean(namespace.value))
  const createAccess = access.answer
  /** Asks the access question again (after an identity change). */
  const recheckAccess = access.recheck

  /** The dry-run that stopped a create: its text and the API server's warnings about it. */
  const stopped = shallowRef<{ text: string; warnings: ApplyWarnings } | null>(null)
  /**
   * The form still holds the text the warnings are about: they show, and
   * Create (Cmd+Enter too) creates it anyway. Any edit drops them; the next
   * press dry-runs and asks again.
   */
  const acknowledged = computed(() => stopped.value !== null && options.manifest(false) === stopped.value.text)
  // Another text is a new question: drop the stop, so the form's later edits
  // no longer build the whole manifest to compare it (acknowledged short-cuts).
  watch(acknowledged, ack => { if (!ack) stopped.value = null })
  /** The warnings' lines while acknowledged, else none. */
  const clusterWarnings = computed(() => (acknowledged.value ? groupWarnings(stopped.value!.warnings) : []))

  const deniedHint = computed(() =>
    createAccess.value.state === 'denied' ? deniedMessage(target.kind, namespace.value) : '')
  const blockedReason = computed(() => options.blocked?.() ?? '')
  const canCreate = computed(() =>
    !busy.value && !opening.value && createAccess.value.state !== 'denied' && !blockedReason.value)

  function failedAfterLeaving(subject: CreateSubject): void {
    notifications.error(`Creating ${subject.kind} ${subject.name} failed`, subject.namespace ? `in ${subject.namespace}` : undefined)
  }

  /** Where the dependents of an object belong: the namespace it is, or the one it is in. */
  function home(subject: CreateSubject): string {
    return target.namespaced ? subject.namespace : subject.name
  }

  type Apply = NonNullable<ReturnType<typeof useScoutClient>['applyManifest']>

  /**
   * The second call: the dependents, once the object exists. Never throws and
   * never touches the form (it may be gone): how it went is the outcome.
   */
  async function createDependents(apply: Apply, dependents: Dependents, where: string): Promise<DependentsAnswer> {
    if (strayDependents(dependents, where).length > 0) {
      return { outcomes: allFailed(dependents, `not sent, as it is not in ${where}`), warnings: NO_WARNINGS }
    }
    creatingDependents.value = true
    try {
      const response = await apply({ clusterId: options.clusterId, manifest: dependentsManifest(dependents), mode: 'CREATE', dryRun: false })
      return { outcomes: readDependents(response, dependents), warnings: applyWarnings(response.results) }
    } catch (err) {
      return { outcomes: allFailed(dependents, err instanceof Error ? err.message : String(err)), warnings: NO_WARNINGS }
    }
  }

  /** The notice with what this press drew beyond base (useApplyWarningsNotice); nothing new, nothing. */
  function noticeDrawn(base: ApplyWarnings, drawn: ApplyWarnings[]): void {
    if (drawn.length === 0) return
    warningsNotice.noticeUnseen({
      clusterId: options.clusterId, title: CREATE_WARNED_TITLE, before: base, after: mergeWarnings(...drawn),
    })
  }

  /** Validates, then dry-runs and creates. Returns whether the object was created. */
  function create(): Promise<boolean> {
    if (busy.value) return Promise.resolve(false)
    running = run()
    return running
  }

  /** Resolves when the create under way (if any) has ended, its second call included. */
  async function settled(): Promise<void> {
    await running
  }

  async function run(): Promise<boolean> {
    generalErrors.value = []
    if (!canCreate.value || !options.validate()) return false
    const apply = client.applyManifest?.bind(client)
    if (!apply) {
      generalErrors.value = ['Creating resources is not available in this app.']
      return false
    }
    busy.value = true
    // Both fixed now: a name changed or a box unticked during the create changes neither.
    const text = options.manifest(false)
    const dependents = options.dependents?.() ?? null
    pending.value = dependents
    const subject: CreateSubject = { kind: target.kind, name: options.name().trim(), namespace: namespace.value }
    // The warnings the user already saw for exactly this text: Create anyway.
    const seen = stopped.value?.text === text ? stopped.value.warnings : null
    // What this press drew after the dry-run's question, for the notice.
    const drawn: ApplyWarnings[] = []
    let base: ApplyWarnings = NO_WARNINGS
    let realStep = false
    try {
      const dryRun = await apply({ clusterId: options.clusterId, manifest: text, mode: 'CREATE', dryRun: true })
      if (!options.interpret(dryRun, subject)) {
        stopped.value = null
        return false
      }
      const dryRunWarnings = applyWarnings(dryRun.results)
      // The cluster warns about an object the user has not seen warned about:
      // stop and ask (the button becomes Create anyway).
      if (!seen && hasWarnings(dryRunWarnings)) {
        stopped.value = { text, warnings: dryRunWarnings }
        return false
      }
      // Left (Cancel, Esc, route change, cluster gone) while the dry-run ran:
      // the user cancelled — the real create never starts.
      if (disposed) return false
      base = seen ?? dryRunWarnings
      drawn.push(dryRunWarnings)
      realStep = true
      creating.value = true
      const response = await apply({ clusterId: options.clusterId, manifest: text, mode: 'CREATE', dryRun: false })
      drawn.push(applyWarnings(response.results))
      if (!options.interpret(response, subject)) {
        stopped.value = null
        if (disposed) failedAfterLeaving(subject)
        noticeDrawn(base, drawn)
        return false
      }
      let report: DependentsReport | null = null
      if (dependents && dependents.objects.length > 0) {
        const answer = await createDependents(apply, dependents, home(subject))
        drawn.push(answer.warnings)
        report = dependentsReport(answer.outcomes, dependents, home(subject))
      }
      const note = [subject.namespace ? `in ${subject.namespace}` : '', report?.note ?? ''].filter(Boolean).join(', ')
      notifications.success(`Created ${subject.kind} ${subject.name}`, note || undefined)
      if (report?.failure) notifications.error(report.failure.title, report.failure.message)
      stopped.value = null
      // Before onCreated: the queue outlives the navigation to the new object
      // and waits for the leave question if it is open.
      noticeDrawn(base, drawn)
      if (!disposed) options.onCreated(subject)
      return true
    } catch (err) {
      stopped.value = null
      if (disposed && realStep) failedAfterLeaving(subject)
      else generalErrors.value = [err instanceof Error ? err.message : String(err)]
      noticeDrawn(base, drawn)
      return false
    } finally {
      busy.value = false
      creating.value = false
      creatingDependents.value = false
      pending.value = null
      options.afterCreate?.()
    }
  }

  /**
   * Open in YAML: the text is fixed at the click, so the form's question is
   * about exactly what Deploy gets. A dependent without a namespace never
   * goes: Deploy would put it into the sidebar's namespace.
   */
  async function openInYaml(): Promise<void> {
    if (opening.value || busy.value) return
    generalErrors.value = []
    const dependents = options.dependents?.() ?? null
    // Opened on purpose, so Secret values are not masked here.
    const text = withDependents(options.manifest(false), dependents)
    const name = options.name().trim()
    if (options.confirmOpenInYaml) {
      opening.value = true
      try {
        if (!(await options.confirmOpenInYaml(dependents))) return
      } finally {
        opening.value = false
      }
      // Left while the form asked: nothing more happens.
      if (disposed) return
    }
    if (dependents?.objects.some(dep => !dep.namespace)) {
      generalErrors.value = ['The objects made after this one need a namespace: name it first.']
      return
    }
    const session = deploySession.get()
    if (session && session.editedManifest.trim()) {
      const answer = await dialogs.confirm({
        title: 'Replace the current manifest in Deploy?',
        message: 'The Deploy editor has content that was not deployed. It will be replaced by this manifest.',
        resourceNames: [`${target.kind} ${name || '(unnamed)'}`],
        confirmLabel: 'Replace',
        warning: true,
      })
      if (answer !== 'confirm' || disposed) return
    }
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

  return {
    generalErrors, busy, creating, creatingDependents, pending, opening, createAccess, deniedHint, blockedReason, canCreate,
    namespace, create, settled, openInYaml, recheckAccess, acknowledged, clusterWarnings,
  }
}
