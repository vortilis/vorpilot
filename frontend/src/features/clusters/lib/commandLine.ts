/**
 * commandLine.ts — one shell command the cluster page prints for the user to
 * copy, built from words so that nothing taken from a kubeconfig file can
 * change what the command does when pasted.
 *
 * - A literal word is ours (`gcloud`, `auth`, `login`) and goes in as is.
 * - A value (a context, a cluster, a profile, a file) comes from the
 *   kubeconfig and is quoted for the shell: POSIX single quotes on macOS and
 *   Linux, PowerShell single quotes on Windows.
 * - A value the app does not know (a masked argument, a resource group the
 *   kubeconfig never names) becomes a placeholder `<name>`, listed in the
 *   result so the page can say to fill it in before running.
 * - A command that reads or writes the kubeconfig runs with the files the
 *   app uses: when Settings chose files other than the default, the command
 *   carries them as KUBECONFIG (the app sets it only in its own process).
 */
import { shellQuote } from '@/lib/kubectlEquivalent'
import { HIDDEN_ARG } from './clusterProvider'

export type Shell = 'posix' | 'powershell'

/** A word: a literal of ours, a value to quote, or a placeholder. */
export type Word = string | { value: string } | { placeholder: string }

export interface CommandContext {
  shell: Shell
  /** KUBECONFIG of the app ("" for the default files): applied to kubeconfig commands. */
  kubeconfig: string
}

export interface BuiltCommand {
  text: string
  /** Names of the placeholders left in the text, in order. */
  placeholders: string[]
  /** A side effect to say under the command (PowerShell keeps $env:KUBECONFIG for the session). */
  note?: string
}

/**
 * A value, or a placeholder when it is unknown, masked, or would read as an
 * option: a value starting with `-` in an argument's place (`k3d cluster stop
 * --all`) changes the command whatever its quoting.
 */
export function valueOr(value: string | undefined, placeholder: string): Word {
  return value && value !== HIDDEN_ARG && !value.startsWith('-') ? { value } : { placeholder }
}

/**
 * PowerShell word: bare only for a plain name, otherwise single-quoted.
 * PowerShell also reads the typographic quotes ‘ ’ ‚ ‛ as single quotes, so
 * each of them is doubled as `'` is; `@` (splatting), `,` (an array) and a
 * leading `-` are never left bare.
 */
export function powershellQuote(value: string): string {
  if (/^[A-Za-z0-9._/:=][A-Za-z0-9._/:=-]*$/.test(value)) return value
  return `'${value.replace(/['‘’‚‛]/g, quote => quote + quote)}'`
}

/** POSIX word: shellQuote, plus a leading `=` quoted (zsh expands `=name` to a path). */
function posixQuote(value: string): string {
  return value.startsWith('=') ? `'${value.replace(/'/g, `'"'"'`)}'` : shellQuote(value)
}

function quote(value: string, shell: Shell): string {
  return shell === 'powershell' ? powershellQuote(value) : posixQuote(value)
}

/**
 * The command of words; `kubeconfig` true for a command that reads or writes
 * the kubeconfig (it then carries the app's KUBECONFIG when set).
 */
export function buildCommand(words: Word[], ctx: CommandContext, kubeconfig = false): BuiltCommand {
  const placeholders: string[] = []
  const text = words.map(word => {
    if (typeof word === 'string') return word
    if ('placeholder' in word) {
      placeholders.push(word.placeholder)
      return `<${word.placeholder}>`
    }
    return quote(word.value, ctx.shell)
  }).join(' ')
  if (!kubeconfig || !ctx.kubeconfig) return { text, placeholders }
  const env = quote(ctx.kubeconfig, ctx.shell)
  if (ctx.shell === 'powershell') {
    return {
      text: `$env:KUBECONFIG=${env}; ${text}`,
      placeholders,
      note: 'Sets KUBECONFIG to the files VorPilot uses for the rest of this PowerShell session.',
    }
  }
  return { text: `KUBECONFIG=${env} ${text}`, placeholders }
}
