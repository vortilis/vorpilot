/**
 * useYamlValidation.ts — YAML validation with debouncing and Monaco markers.
 *
 * Provides:
 * - Live YAML syntax validation (300ms debounce)
 * - Validation result tracking (errors, warnings, documents)
 * - Monaco editor marker generation (red squiggles)
 * - Original identity extraction for classification
 *
 * Uses useDebounceFn from @vueuse/core to prevent excessive
 * re-validation during rapid typing.
 */
import { ref, computed, toValue } from 'vue'
import { useDebounceFn } from '@vueuse/core'
import { monaco } from '@/lib/monacoWorker'
import {
  validateYamlSyntax,
  generateMonacoMarkers,
  type ValidationResult,
  type ResourceIdentity,
} from '@/features/resources/utils/yamlValidation'
import type { YamlValidationReturn, YamlValidationOptions } from './types'

/**
 * YAML validation composable with debouncing and Monaco markers.
 *
 * @param options - Configuration with content refs and editor model getters
 * @returns Validation state, computed values, and methods
 */
export function useYamlValidation(options: YamlValidationOptions): YamlValidationReturn {
  const {
    editedManifest,
    mode,
    getEditorModel,
    showDiff,
    getDiffModifiedModel,
  } = options

  // ═══════════════════════════════════════════════════════════════════════════
  // State
  // ═══════════════════════════════════════════════════════════════════════════

  /** Validation result from last validation run */
  const validationResult = ref<ValidationResult | null>(null)

  /** Original resource identity (for classification during save) */
  const originalIdentity = ref<ResourceIdentity | null>(null)

  // ═══════════════════════════════════════════════════════════════════════════
  // Computed
  // ═══════════════════════════════════════════════════════════════════════════

  /** True if YAML syntax is valid (no errors) */
  const isYamlValid = computed(() => validationResult.value?.valid ?? true)

  /** Validation status for UI display */
  const validationStatus = computed(() => {
    if (!validationResult.value) {
      return { status: 'none', text: '' }
    }

    const errorCount = validationResult.value.errors.length
    const warnCount = validationResult.value.warnings.length

    if (errorCount > 0) {
      return { status: 'error', text: `${errorCount} error(s)` }
    }

    if (warnCount > 0) {
      return { status: 'warning', text: `${warnCount} warning(s)` }
    }

    return { status: 'none', text: '' }
  })

  // ═══════════════════════════════════════════════════════════════════════════
  // Internal: Debounced Validation
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Debounced validation function (300ms delay).
   * Called internally by validate() method.
   */
  const debouncedValidate = useDebounceFn(() => {
    validationResult.value = validateYamlSyntax(toValue(editedManifest))
    updateMarkers()
  }, 300)

  // ═══════════════════════════════════════════════════════════════════════════
  // Methods
  // ═══════════════════════════════════════════════════════════════════════════

  /**
   * Trigger validation (debounced).
   * Only validates in edit mode.
   */
  function validate(): void {
    if (toValue(mode) === 'edit') {
      debouncedValidate()
    }
  }

  /**
   * Update Monaco editor markers (red squiggles for errors).
   * Handles both regular editor and diff editor.
   */
  function updateMarkers(): void {
    // Get the correct model based on diff state
    let model: monaco.editor.ITextModel | null = null

    if (toValue(showDiff)) {
      model = getDiffModifiedModel()
    } else {
      model = getEditorModel()
    }

    if (!model) return

    // Generate markers from validation result
    const markers = validationResult.value
      ? generateMonacoMarkers(validationResult.value.errors, validationResult.value.warnings)
      : []

    // Apply markers to model
    // Cast MonacoMarker[] to monaco.editor.IMarkerData[] (compatible types)
    monaco.editor.setModelMarkers(model, 'yaml-validation', markers as monaco.editor.IMarkerData[])
  }

  /**
   * Set validation result directly (for restore from session).
   */
  function setValidationResult(result: ValidationResult | null): void {
    validationResult.value = result
  }

  /**
   * Set original identity (for classification).
   */
  function setOriginalIdentity(identity: ResourceIdentity | null): void {
    originalIdentity.value = identity
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Return
  // ═══════════════════════════════════════════════════════════════════════════

  return {
    // State
    validationResult,
    originalIdentity,

    // Computed
    isYamlValid,
    validationStatus,

    // Methods
    validate,
    updateMarkers,
    setValidationResult,
    setOriginalIdentity,
  }
}
