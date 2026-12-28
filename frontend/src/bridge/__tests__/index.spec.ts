import { afterEach, describe, expect, it } from 'vitest'
import * as GenProject from '../../../wailsjs/go/bridge/ProjectBridge'
import * as GenDocument from '../../../wailsjs/go/bridge/DocumentBridge'
import * as GenTypography from '../../../wailsjs/go/bridge/TypographyBridge'
import * as GenExport from '../../../wailsjs/go/bridge/ExportBridge'
import * as GenPluginAndWindow from '../../../wailsjs/go/bridge/PluginAndWindowBridge'
import { DocumentBridge, ExportBridge, PluginAndWindowBridge, ProjectBridge, TypographyBridge, setTransport, type Transport } from '..'

afterEach(() => setTransport(null))

const services = [
  ['ProjectBridge', ProjectBridge, GenProject],
  ['DocumentBridge', DocumentBridge, GenDocument],
  ['TypographyBridge', TypographyBridge, GenTypography],
  ['ExportBridge', ExportBridge, GenExport],
  ['PluginAndWindowBridge', PluginAndWindowBridge, GenPluginAndWindow],
] as const

describe('bridge facade', () => {
  it.each(services)('%s exposes exactly the generated binding methods', (_, facade, generated) => {
    expect(Object.keys(facade).sort()).toEqual(Object.keys(generated).sort())
  })

  it('routes every call through the transport as "<Service>.<Method>" with its args', async () => {
    const calls: [string, unknown[]][] = []
    const t: Transport = {
      call<T>(method: string, args: unknown[]): Promise<T> {
        calls.push([method, args])
        return Promise.resolve(method as T)
      },
      on: () => () => {},
    }
    setTransport(t)

    await expect(ProjectBridge.MoveNode('n1', 'p1', 2)).resolves.toBe('ProjectBridge.MoveNode')
    await ProjectBridge.UpdateNodeMetadata('n1', 'chapter', false, { 'com.x': { k: 1 } })
    await TypographyBridge.SolvePreamble('lualatex', { fontSize: '11pt' })
    await ExportBridge.RunBatchExport(['pdf'])

    expect(calls).toEqual([
      ['ProjectBridge.MoveNode', ['n1', 'p1', 2]],
      ['ProjectBridge.UpdateNodeMetadata', ['n1', 'chapter', false, { 'com.x': { k: 1 } }]],
      ['TypographyBridge.SolvePreamble', ['lualatex', { fontSize: '11pt' }]],
      ['ExportBridge.RunBatchExport', [['pdf']]],
    ])
  })

  it('service objects are frozen', () => {
    expect(Object.isFrozen(ProjectBridge)).toBe(true)
  })
})
