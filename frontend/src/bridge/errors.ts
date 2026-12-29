// BridgeError: the only error shape a bridge call rejects with
// (06-ipc §BridgeError). In the main window, Go sends it as JSON text and Wails
// rejects the call with an Error that has this text as its message.

export const ERROR_CODES = [
  'ERR_PROJECT_NOT_OPEN',
  'ERR_LAST_NODE_PROTECTED',
  'ERR_PATH_TRAVERSAL',
  'ERR_CYCLIC_DEPENDENCY',
  'ERR_PREFLIGHT_FAILED',
  'ERR_ENGINE_NOT_FOUND',
  'ERR_PLUGIN_SIGNATURE',
  'ERR_LICENSE_REQUIRED',
  'ERR_PERMISSION_DENIED',
  'ERR_VALIDATION_FAILED',
  'ERR_REVISION_CONFLICT',
  'ERR_INTERNAL',
] as const

export type ErrorCode = (typeof ERROR_CODES)[number]

export interface BridgeError {
  code: ErrorCode
  message: string
  details?: unknown
}

const KNOWN_CODES: ReadonlySet<string> = new Set(ERROR_CODES)

/** Narrows only objects with a known ErrorCode and a string message. */
export function isBridgeError(e: unknown): e is BridgeError {
  if (typeof e !== 'object' || e === null) return false
  const { code, message } = e as { code?: unknown; message?: unknown }
  return typeof code === 'string' && KNOWN_CODES.has(code) && typeof message === 'string'
}

/**
 * Normalises whatever a transport rejected with into a BridgeError, so callers
 * only ever handle one shape. A BridgeError as JSON text, plain or as the
 * message of an Error, is parsed; anything else becomes ERR_INTERNAL with its
 * text as the message.
 */
export function toBridgeError(e: unknown): BridgeError {
  if (isBridgeError(e)) return e
  const text = e instanceof Error ? e.message : e
  if (typeof text !== 'string') return { code: 'ERR_INTERNAL', message: 'unexpected bridge failure' }
  try {
    const parsed: unknown = JSON.parse(text)
    if (isBridgeError(parsed)) return parsed
  } catch {
    // not JSON: fall through
  }
  return { code: 'ERR_INTERNAL', message: text }
}
