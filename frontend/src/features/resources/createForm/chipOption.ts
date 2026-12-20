/**
 * chipOption.ts — an option of a chip list field (ChipListField): kept in a
 * module of its own so composables that build options need not import a
 * component.
 */
export interface ChipOption {
  value: string
  /** A short mark beside the value ("cluster-wide"). */
  note?: string
}
