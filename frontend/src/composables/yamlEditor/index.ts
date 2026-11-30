/**
 * yamlEditor/index.ts — Barrel export for YamlEditor composables.
 *
 * Usage:
 * ```typescript
 * import {
 *   useYamlEditorState,
 *   useYamlValidation,
 *   useMonacoEditor,
 *   useYamlTemplates,
 *   useYamlOperations,
 *   useYamlKeyboard,
 *   type YamlEditorProps,
 * } from '@/composables/yamlEditor'
 * ```
 */

// Composables
export { useYamlEditorState } from './useYamlEditorState'
export { useYamlValidation } from './useYamlValidation'
export { useMonacoEditor } from './useMonacoEditor'
export { useYamlTemplates } from './useYamlTemplates'
export { useYamlOperations } from './useYamlOperations'
export { useYamlKeyboard } from './useYamlKeyboard'
export { useYamlHistory } from './useYamlHistory'
export { useDeployValidation } from './useDeployValidation'

// Types
export type {
  // Component types
  YamlEditorProps,
  YamlEditorEmits,
  // Return types
  YamlEditorStateReturn,
  YamlValidationReturn,
  MonacoEditorReturn,
  YamlTemplatesReturn,
  YamlOperationsReturn,
  YamlKeyboardReturn,
  UseDeployValidationReturn,
  // Options types
  YamlValidationOptions,
  MonacoEditorOptions,
  YamlTemplatesOptions,
  YamlOperationsOptions,
  YamlKeyboardOptions,
  YamlHistoryReturn,
  YamlHistoryOptions,
} from './types'
