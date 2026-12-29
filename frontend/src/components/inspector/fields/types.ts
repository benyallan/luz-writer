import type { ast } from '../../../bridge'

/** Props of every field. A field emits `change` with a value its control allows. */
export interface FieldProps {
  /** Id of the control, for its label. */
  id: string
  descriptor: ast.PropertyDescriptor
  value: unknown
  options: ast.PropertyOption[]
  invalid: boolean
  /** Id of the text that describes the control. */
  describedby: string | undefined
}
