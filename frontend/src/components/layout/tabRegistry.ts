// Tab-kind registry: maps a WorkspaceTab kind to the component that renders its content.
// Contract (LW-086): registerTabKind(kind, component). Panels (node editor, preamble form, …)
// register themselves; TabGroup resolves the active tab's kind here and renders a placeholder
// when nothing is registered.
import { markRaw, shallowReactive, type Component, type InjectionKey } from 'vue'
import type { WorkspaceTab } from '../../layout/types'

export type TabKind = WorkspaceTab['kind']

/** Props every registered tab component receives. */
export interface TabComponentProps {
  tab: WorkspaceTab
  groupId: string
}

/** Moves a tab to a window of its own (LW-104). Provided where that is possible: in the main window. */
export const POP_OUT: InjectionKey<(tab: WorkspaceTab) => void> = Symbol('popOut')

const registry = shallowReactive(new Map<TabKind, Component>())

/** Registers (or replaces) the component that renders tabs of `kind`. */
export function registerTabKind(kind: TabKind, component: Component): void {
  registry.set(kind, markRaw(component))
}

/** Component registered for `kind`, or null when none is (callers render a placeholder). */
export function resolveTabKind(kind: string): Component | null {
  return registry.get(kind as TabKind) ?? null
}

/** Removes every registration. Test helper. */
export function clearTabKinds(): void {
  registry.clear()
}
