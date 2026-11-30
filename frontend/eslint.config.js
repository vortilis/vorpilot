/**
 * ESLint flat config for Vue 3 + TypeScript
 * Minimal setup with vue3-essential rules
 */
import globals from 'globals'
import pluginVue from 'eslint-plugin-vue'
import tseslint from 'typescript-eslint'

// The package entry brings every Monaco language and its workers back;
// the editor comes from lib/monacoWorker.ts.
const MONACO_ENTRY = {
  name: 'monaco-editor',
  allowTypeImports: true,
  message: "Import monaco from '@/lib/monacoWorker': the package entry loads every language and its workers.",
}
// The same set through the package's documented subpaths: the full editor
// (`index`, `editor/editor.main`), the language services and all tokenizers.
const MONACO_FULL = {
  regex: '^monaco-editor/(index|editor/editor\\.main|languages/features/|languages/definitions/register\\.all|basic-languages/)',
  allowTypeImports: true,
  message: MONACO_ENTRY.message,
}

/**
 * The open core never imports an extension's frontend (src/enterprise, laid in
 * for the extension's build): it reaches it only through the extension registry
 * (src/extensions), whose loader globs src/enterprise/index.ts.
 * Matched against the import string as written — alias or relative, static or
 * import() — in core files and core tests alike.
 */
const ENTERPRISE_IMPORT = '(^@/enterprise(/|$)|(^|/)enterprise(/|$))'
const ENTERPRISE_MESSAGE = 'The extension (src/enterprise): the core reaches it only through the extension registry (src/extensions), never by import.'
// esquery's regex literal ends at the first '/', even an escaped one.
const ENTERPRISE_RE = `/${ENTERPRISE_IMPORT.replaceAll('/', '\\x2F')}/`
// What no-restricted-imports does not see. import(): lazy routes and components, a
// template literal included; vi.mock / vi.doMock / vi.importActual: a core test
// naming an extension module; import.meta.glob: the loader's way in, kept for
// src/extensions/load.ts alone.
const ENTERPRISE_SYNTAX = [
  { selector: `ImportExpression[source.value=${ENTERPRISE_RE}]`, message: ENTERPRISE_MESSAGE },
  { selector: `ImportExpression > TemplateLiteral.source > TemplateElement[value.raw=${ENTERPRISE_RE}]`, message: ENTERPRISE_MESSAGE },
  { selector: `CallExpression[callee.object.name='vi'] > Literal.arguments[value=${ENTERPRISE_RE}]`, message: ENTERPRISE_MESSAGE },
]
const ENTERPRISE_GLOB = {
  selector: `CallExpression[callee.object.type='MetaProperty'][callee.property.name=/^glob/] Literal[value=/enterprise/]`,
  message: ENTERPRISE_MESSAGE,
}

export default tseslint.config(
  // Global ignores (generated protobuf code: the core's src/gen, an extension's src/enterprise/gen)
  {
    ignores: ['dist/', 'dist-web/', 'node_modules/', 'wailsjs/', 'src/**/*.d.ts', 'src/gen/', 'src/enterprise/gen/']
  },

  // Base JS/TS config
  ...tseslint.configs.recommended,

  // Vue essential rules (errors only, no style)
  ...pluginVue.configs['flat/essential'],

  // Project-specific config
  {
    files: ['src/**/*.{ts,vue}'],
    languageOptions: {
      globals: {
        ...globals.browser
      },
      parserOptions: {
        parser: tseslint.parser,
        ecmaVersion: 'latest',
        sourceType: 'module'
      }
    },
    rules: {
      // Relax some TS rules for gradual adoption
      '@typescript-eslint/no-explicit-any': 'warn',
      '@typescript-eslint/no-unused-vars': ['warn', {
        argsIgnorePattern: '^_',
        varsIgnorePattern: '^_'
      }],
      // Allow short-circuit and standalone expressions (Vue reactivity pattern)
      '@typescript-eslint/no-unused-expressions': 'off',

      '@typescript-eslint/no-restricted-imports': ['error', { paths: [MONACO_ENTRY], patterns: [MONACO_FULL] }],

      // Vue specific
      'vue/multi-word-component-names': 'off', // Allow single-word names
      'vue/no-v-html': 'warn' // Security warning, not error
    }
  },

  // The core does not import the extension. Its own files are linted
  // with the same base rules (`eslint src/enterprise` from its checkout).
  {
    files: ['src/**/*.{ts,vue}'],
    ignores: ['src/enterprise/**'],
    rules: {
      '@typescript-eslint/no-restricted-imports': ['error', {
        paths: [MONACO_ENTRY],
        patterns: [MONACO_FULL, { regex: ENTERPRISE_IMPORT, message: ENTERPRISE_MESSAGE }],
      }],
      'no-restricted-syntax': ['error', ...ENTERPRISE_SYNTAX, ENTERPRISE_GLOB],
    },
  },
  {
    files: ['src/extensions/load.ts'],
    rules: {
      'no-restricted-syntax': ['error', ...ENTERPRISE_SYNTAX],
    },
  }
)
