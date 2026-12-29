// The writer of .luz-workspace.json (LW-089). Several owners keep their part of the session there
// (the theme, the layout), and each save replaces the whole file, so all saves go through update():
// one at a time, each on the state the one before left.
import { acceptHMRUpdate, defineStore } from 'pinia'
import { ProjectBridge } from '../bridge'

export type WorkspaceSession = Awaited<ReturnType<typeof ProjectBridge.LoadWorkspaceSession>>

export const useSessionStore = defineStore('session', () => {
  /** Settles when every save so far has ended; never rejects. */
  let last: Promise<void> = Promise.resolve()

  /** Changes the open project's session and saves it; rejects with the bridge error. */
  function update(change: (session: WorkspaceSession) => void): Promise<void> {
    const run = last.then(async () => {
      const session = await ProjectBridge.LoadWorkspaceSession()
      change(session)
      await ProjectBridge.SaveWorkspaceSession(session)
    })
    last = run.catch(() => undefined)
    return run
  }

  /** Resolves when no save is running. */
  function settled(): Promise<void> {
    return last
  }

  return { update, settled }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useSessionStore, import.meta.hot))
