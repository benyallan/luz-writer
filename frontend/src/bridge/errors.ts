// BridgeError: the only error shape a bridge call rejects with
// (06-ipc §BridgeError). The Go side serialises *bridge.BridgeError through
// Wails' ErrorFormatter, so a rejected call carries this object, not a string.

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
 * only ever handle one shape. A JSON string holding a BridgeError (the shape
 * Wails used before ErrorFormatter) is parsed; anything else becomes
 * ERR_INTERNAL with its text as the message.
 */
export function toBridgeError(e: unknown): BridgeError {
  if (isBridgeError(e)) return e
  if (typeof e === 'string') {
    try {
      const parsed: unknown = JSON.parse(e)
      if (isBridgeError(parsed)) return parsed
    } catch {
      // not JSON: fall through
    }
    return { code: 'ERR_INTERNAL', message: e }
  }
  if (e instanceof Error) return { code: 'ERR_INTERNAL', message: e.message }
  return { code: 'ERR_INTERNAL', message: 'unexpected bridge failure' }
}
