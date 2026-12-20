/**
 * helmEquivalent.ts — the helm command that does what a Helm release dialog
 * is about to do: rollback (a redeploy is a rollback to the current revision),
 * uninstall, an upgrade with new values and one to another chart version, the
 * install of a new chart, and the mapping of removed APIs (a plugin's).
 * Pure builders; the dialogs show the result with a copy button
 * (KubectlEquivalent.vue with tool="helm").
 *
 * - Built from what the dialog sends Scout, so it follows the choices made in
 *   the dialog (keep history).
 * - A rollback or upgrade waits for the resources like the app does (`--wait`;
 *   Helm 3 reads it as true, Helm 4 as the watcher strategy), with the
 *   server's operation timeout once the plan has told it (`--timeout`).
 * - The context follows the kubectl rule (contextOfPlatform): `--kube-context`
 *   on Desktop, none on Server.
 */
import { shellQuote, type ContextOf } from './kubectlEquivalent'

/** The release a command acts on. */
export interface HelmTarget {
  clusterId: string
  namespace: string
  name: string
}

function tail(target: HelmTarget, contextOf: ContextOf): string[] {
  const context = contextOf(target.clusterId)
  const args = ['-n', shellQuote(target.namespace)]
  if (context) args.push('--kube-context', shellQuote(context))
  return args
}

/** `--timeout <n>s` when the server's timeout is known (0: the CLI default). */
function timeout(seconds: number): string[] {
  return seconds > 0 ? ['--timeout', `${seconds}s`] : []
}

/** `helm rollback` to revision (the current one for a redeploy). */
export function helmRollbackCommand(target: HelmTarget, revision: number, contextOf: ContextOf, timeoutSeconds = 0): string {
  return ['helm', 'rollback', shellQuote(target.name), String(revision), ...tail(target, contextOf), '--wait', ...timeout(timeoutSeconds)].join(' ')
}

/**
 * `helm upgrade` with the new values in a file, replacing the previous ones
 * (`--reset-values`). A values upgrade uses the chart the release stores; the
 * CLI needs that chart, so the command names it by name and version. A chart
 * upgrade passes the chart's reference in its source (helmChartRef).
 */
export function helmUpgradeValuesCommand(target: HelmTarget, chart: string, version: string, contextOf: ContextOf, timeoutSeconds = 0): string {
  const args = ['helm', 'upgrade', shellQuote(target.name), shellQuote(chart)]
  if (version) args.push('--version', shellQuote(version))
  return [...args, ...tail(target, contextOf), '-f', 'values.yaml', '--reset-values', '--wait', ...timeout(timeoutSeconds)].join(' ')
}

/** A chart source as the CLI knows it: a repository added by name, or an OCI repository. */
export interface HelmSourceRef {
  name: string
  kind: string
  url: string
}

/**
 * The chart's reference in a source: `oci://…/<chart>` for an OCI repository,
 * `<repo>/<chart>` for an HTTP one (the repository added under the source's
 * name — on Desktop it is the user's own `helm repo add`). Unquoted: the
 * upgrade command quotes it.
 */
export function helmChartRef(source: HelmSourceRef, chart: string): string {
  if (source.kind === 'oci') return `${source.url.replace(/\/+$/, '')}/${chart}`
  return `${source.name}/${chart}`
}

/** `helm repo add` for an HTTP source the CLI may not know yet ('' for OCI). */
export function helmRepoAddCommand(source: HelmSourceRef): string {
  if (source.kind === 'oci') return ''
  return ['helm', 'repo', 'add', shellQuote(source.name), shellQuote(source.url)].join(' ')
}

/**
 * `helm install` of chart (its reference in the source, helmChartRef) at
 * version, creating the namespace when asked; `-f values.yaml` only when the
 * user overrides something (the file holds the overrides, not the defaults).
 */
export function helmInstallCommand(
  target: HelmTarget, chart: string, version: string, opts: { createNamespace: boolean; overrides: boolean },
  contextOf: ContextOf, timeoutSeconds = 0,
): string {
  const args = ['helm', 'install', shellQuote(target.name), shellQuote(chart)]
  if (version) args.push('--version', shellQuote(version))
  args.push(...tail(target, contextOf))
  if (opts.createNamespace) args.push('--create-namespace')
  if (opts.overrides) args.push('-f', 'values.yaml')
  return [...args, '--wait', ...timeout(timeoutSeconds)].join(' ')
}

/** Where the CLI's own mapping of a release's records comes from. */
export const MAPKUBEAPIS_PLUGIN = 'https://github.com/helm/helm-mapkubeapis'

/**
 * The CLI's way to map the APIs a release's records name that the cluster no
 * longer serves: install the helm-mapkubeapis plugin, then run it on the
 * release. The plugin maps by its own table, so its result may differ from
 * the app's (which maps to what the cluster serves). Helm 4 refuses an
 * unsigned plugin from a repository without --verify=false, a flag Helm 3
 * does not know: the install line says so in a shell comment, which a paste
 * runs as is.
 */
export function helmMapAPIsCommands(target: HelmTarget, contextOf: ContextOf): string[] {
  const context = contextOf(target.clusterId)
  const run = ['helm', 'mapkubeapis', shellQuote(target.name), '--namespace', shellQuote(target.namespace)]
  if (context) run.push('--kube-context', shellQuote(context))
  return [`helm plugin install ${MAPKUBEAPIS_PLUGIN}  # Helm 4: add --verify=false (the plugin is not signed)`, run.join(' ')]
}

/** `helm uninstall`, keeping the history when asked. */
export function helmUninstallCommand(target: HelmTarget, keepHistory: boolean, contextOf: ContextOf, timeoutSeconds = 0): string {
  const args = ['helm', 'uninstall', shellQuote(target.name), ...tail(target, contextOf)]
  if (keepHistory) args.push('--keep-history')
  return [...args, ...timeout(timeoutSeconds)].join(' ')
}
