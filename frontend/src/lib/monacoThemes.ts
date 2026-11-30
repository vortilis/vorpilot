/**
 * Monaco Editor Custom Themes
 *
 * Defines custom Monaco themes to match app themes (monokai, dracula).
 * Themes must be registered before creating any editor instances.
 *
 * ⚠️ NOT to be imported from the app entry. This module imports monaco, so
 * anything on the startup path that reaches it drags the whole 4 MB editor
 * chunk into the entry bundle — Vite then emits a <link rel="modulepreload">
 * for it in index.html, and the document cannot finish loading until it has
 * been fetched and evaluated. On Windows that is measured in seconds, and the
 * window is not shown until the document finishes. registerMonacoThemes() is
 * therefore called from useMonacoEditor, which already lives in the lazy chunk.
 */

import { monaco } from './monacoWorker'

/** Guards registerMonacoThemes against repeated work — see its contract. */
let themesRegistered = false

/**
 * Register custom Monaco themes to match app themes.
 *
 * Contract: must run before the first editor is constructed and before any
 * monaco.editor.setTheme() call naming one of our themes — Monaco throws on an
 * unknown theme id. Idempotent, so every entry point into the editor may call
 * it without coordinating with the others.
 */
export function registerMonacoThemes(): void {
  if (themesRegistered) return
  themesRegistered = true

  // Monokai theme (matches themeStore 'monokai')
  monaco.editor.defineTheme('monokai', {
    base: 'vs-dark',
    inherit: true,
    rules: [
      { token: 'type', foreground: '66d9ef', fontStyle: 'italic' },
      { token: 'key', foreground: 'a6e22e' },
      { token: 'string', foreground: 'e6db74' },
      { token: 'number', foreground: 'ae81ff' },
      { token: 'comment', foreground: '75715e', fontStyle: 'italic' },
      { token: 'keyword', foreground: 'f92672' },
    ],
    colors: {
      'editor.background': '#272822',
      'editor.foreground': '#f8f8f2',
      'editor.lineHighlightBackground': '#3e3d32',
      'editor.selectionBackground': '#49483e',
      'editorCursor.foreground': '#f8f8f0',
      'editorWhitespace.foreground': '#3b3a32',
    },
  })

  // Dracula theme (matches themeStore 'dracula')
  monaco.editor.defineTheme('dracula', {
    base: 'vs-dark',
    inherit: true,
    rules: [
      { token: 'type', foreground: '8be9fd', fontStyle: 'italic' },
      { token: 'key', foreground: '50fa7b' },
      { token: 'string', foreground: 'f1fa8c' },
      { token: 'number', foreground: 'bd93f9' },
      { token: 'comment', foreground: '6272a4', fontStyle: 'italic' },
      { token: 'keyword', foreground: 'ff79c6' },
    ],
    colors: {
      'editor.background': '#282a36',
      'editor.foreground': '#f8f8f2',
      'editor.lineHighlightBackground': '#44475a',
      'editor.selectionBackground': '#44475a',
      'editorCursor.foreground': '#f8f8f0',
      'editorWhitespace.foreground': '#424450',
    },
  })

  console.log('[Monaco] Custom themes registered: monokai, dracula')
}

/** Map app theme to Monaco theme */
export const monacoThemeMap: Record<string, string> = {
  dark: 'vs-dark',
  light: 'vs',
  monokai: 'monokai',
  dracula: 'dracula',
}
