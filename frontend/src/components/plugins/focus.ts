/** Whether the control that had the focus is gone, or was disabled meanwhile. */
export function focusLost(): boolean {
  const el = document.activeElement
  return !el || el === document.body || el.matches(':disabled')
}
