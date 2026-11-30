/**
 * yaml-editor/index.ts — Barrel exports for YamlEditor subcomponents.
 *
 * Contains extracted components from YamlEditor.vue:
 * - EditTemplateDialog: Dialog for editing template name/description
 * - DiscardChangesDialog: Confirmation dialog for discarding changes
 * - YamlEditorHeader: Header with controls, status, and template actions
 * - TemplateSidebar: Vertical resizable sidebar with MACROS/OTHER sections
 */
export { default as EditTemplateDialog } from './EditTemplateDialog.vue'
export { default as DiscardChangesDialog } from './DiscardChangesDialog.vue'
export { default as YamlEditorHeader } from './YamlEditorHeader.vue'
export { default as TemplateSidebar } from './TemplateSidebar.vue'
