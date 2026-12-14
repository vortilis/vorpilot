/**
 * dialogSizes.ts — the one dialog size beyond the standard widths (max-w-sm
 * to max-w-2xl), for large content: diffs, manifests, chart values, exported
 * reports. Most of the window, as a column whose editor takes the height left
 * (the dialog is a grid otherwise); a short window scrolls it rather than
 * crushing the editor.
 */
export const LARGE_DIALOG = 'flex flex-col w-[80vw] max-w-[80vw] h-[80vh] overflow-y-auto'
