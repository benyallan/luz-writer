import { describe, expect, it } from 'vitest'
import { ERROR_CODES, isBridgeError, toBridgeError } from '../errors'

describe('isBridgeError', () => {
  it.each(ERROR_CODES)('narrows an object with code %s', (code) => {
    expect(isBridgeError({ code, message: 'm' })).toBe(true)
    expect(isBridgeError({ code, message: 'm', details: { problems: [] } })).toBe(true)
  })

  it.each([
    ['unknown code', { code: 'ERR_NOPE', message: 'm' }],
    ['missing message', { code: 'ERR_INTERNAL' }],
    ['non-string message', { code: 'ERR_INTERNAL', message: 1 }],
    ['string', 'ERR_INTERNAL: boom'],
    ['Error', new Error('boom')],
    ['null', null],
    ['undefined', undefined],
    ['number', 42],
  ])('rejects %s', (_, value) => {
    expect(isBridgeError(value)).toBe(false)
  })
})

describe('toBridgeError', () => {
  it('returns a BridgeError unchanged', () => {
    const e = { code: 'ERR_PROJECT_NOT_OPEN', message: 'no project' }
    expect(toBridgeError(e)).toBe(e)
  })

  it('parses a JSON string holding a BridgeError', () => {
    expect(toBridgeError('{"code":"ERR_PATH_TRAVERSAL","message":"bad path"}')).toEqual({
      code: 'ERR_PATH_TRAVERSAL',
      message: 'bad path',
    })
  })

  it('parses the JSON text in the Error that Wails rejects with', () => {
    const text = '{"code":"ERR_VALIDATION_FAILED","message":"bad","details":{"problems":["x"]}}'
    expect(toBridgeError(new Error(text))).toEqual({
      code: 'ERR_VALIDATION_FAILED',
      message: 'bad',
      details: { problems: ['x'] },
    })
  })

  it('wraps a plain string, an Error and anything else as ERR_INTERNAL', () => {
    expect(toBridgeError('boom')).toEqual({ code: 'ERR_INTERNAL', message: 'boom' })
    expect(toBridgeError('{"code":"ERR_NOPE","message":"x"}').code).toBe('ERR_INTERNAL')
    expect(toBridgeError(new Error('kaput'))).toEqual({ code: 'ERR_INTERNAL', message: 'kaput' })
    expect(toBridgeError(7)).toEqual({ code: 'ERR_INTERNAL', message: 'unexpected bridge failure' })
  })
})
