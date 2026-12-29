import type { ast } from '../../../bridge'

/** Props of every field. A field emits `change` with the value the author chose. One with a text
 *  emits `draft` too, while the author types: the text, and the value it stands for. */
export interface FieldProps {
  /** Id of the control, for its label. */
  id: string
  descriptor: ast.PropertyDescriptor
  /** The value, or the text being typed. */
  value: unknown
  options: ast.PropertyOption[]
  invalid: boolean
  /** Id of the text that describes the control. */
  describedby: string | undefined
}
