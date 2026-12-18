<script setup lang="ts">
// Compositions editor (LW-098): create, edit and delete the project's build compositions and
// preview the resolved node order. Edits stay in a local draft until Save, which sends the
// whole list with ProjectBridge.SaveCompositions; Go validates and the manifest-updated event
// refreshes the workspace store. The preview is informative; Go decides the real build order.
import { computed, ref, useId, watch } from 'vue'
import { ProjectBridge, toBridgeError, type workspace as models } from '../../bridge'
import type { BuildComposition, NodeItem } from '../../types/manifest'
import { useWorkspaceStore } from '../../stores/workspace'
import { MODES, STRATEGIES, resolveOrder } from './resolveOrder'
import { newUlid } from '../../utils/ulid'

const workspace = useWorkspaceStore()
/** Radio group names unique per editor instance (two editors must not share a group). */
const radioName = useId()

const MODE_LABELS: Record<string, string> = {
  merged: 'Merged — one document',
  split_per_node: 'Split — one document per selected node',
}
const STRATEGY_LABELS: Record<string, string> = {
  all: 'Whole book',
  explicit: 'Chosen nodes, in this order',
}

function clone(list: BuildComposition[]): BuildComposition[] {
  return list.map((c) => ({
    ...c,
    selection: { ...c.selection, nodeIds: [...(c.selection.nodeIds ?? [])] },
  }))
}

const draft = ref<BuildComposition[]>([])
const dirty = ref(false)
const saving = ref(false)
// edits counts the changes made to the draft, so a save keeps `dirty` when the draft changed
// while SaveCompositions ran (those edits were not sent; LW-215).
let edits = 0
const selectedId = ref<string | null>(null)
const pendingDelete = ref<string | null>(null)

function resetDraft(): void {
  draft.value = clone(workspace.manifest?.compositions ?? [])
  dirty.value = false
  pendingDelete.value = null
  if (!draft.value.some((c) => c.id === selectedId.value)) selectedId.value = draft.value[0]?.id ?? null
}

// Follow the manifest while there is nothing unsaved here.
watch(
  () => workspace.manifest?.compositions,
  () => {
    if (!dirty.value) resetDraft()
  },
  { immediate: true },
)

const tree = computed<NodeItem[]>(() => workspace.manifest?.tree ?? [])
const selected = computed(() => draft.value.find((c) => c.id === selectedId.value) ?? null)

interface FlatNode {
  id: string
  title: string
  depth: number
  excluded: boolean
}
const flatTree = computed<FlatNode[]>(() => {
  const out: FlatNode[] = []
  const visit = (nodes: NodeItem[], depth: number, excludedAbove: boolean) => {
    for (const n of nodes) {
      const excluded = excludedAbove || n.excludeFromDefaultBuild
      out.push({ id: n.id, title: n.title, depth, excluded })
      visit(n.children, depth + 1, excluded)
    }
  }
  visit(tree.value, 0, false)
  return out
})
const indent = (depth: number) => '\u00a0\u00a0'.repeat(depth)
const titleOf = (id: string) => flatTree.value.find((n) => n.id === id)?.title ?? `Missing node (${id})`

const resolution = computed(() => (selected.value ? resolveOrder(tree.value, selected.value) : null))

/** Problems that block Save, by composition id. */
const problems = computed<Map<string, string>>(() => {
  const out = new Map<string, string>()
  for (const c of draft.value) {
    if (c.name.trim() === '') out.set(c.id, 'Give the composition a name.')
    else if (c.selection.strategy === 'explicit' && c.selection.nodeIds.length === 0)
      out.set(c.id, 'Choose at least one node, or use the whole book.')
    else if (c.selection.strategy === 'explicit' && missingIn(c).length > 0)
      out.set(c.id, 'Some chosen nodes no longer exist: remove them before saving.')
    else if (c.selection.strategy === 'explicit') {
      const overlap = overlapIn(c)
      if (overlap !== null) out.set(c.id, overlap)
    }
  }
  return out
})

/** Parent id of each node in the tree ('' for a root). */
const parentOf = computed<Map<string, string>>(() => {
  const out = new Map<string, string>()
  const visit = (nodes: NodeItem[], parent: string) => {
    for (const n of nodes) {
      if (!out.has(n.id)) out.set(n.id, parent)
      visit(n.children, n.id)
    }
  }
  visit(tree.value, '')
  return out
})

/**
 * Why an explicit selection repeats itself, or null: a node listed twice, or a node inside
 * another listed node (already included with it). Go rejects both (LW-128).
 */
function overlapIn(c: BuildComposition): string | null {
  const listed = new Set<string>()
  for (const id of c.selection.nodeIds) {
    if (listed.has(id)) return `${titleOf(id)} is listed twice: remove one before saving.`
    listed.add(id)
  }
  for (const id of c.selection.nodeIds) {
    const seen = new Set<string>()
    for (let a = parentOf.value.get(id) ?? ''; a !== '' && !seen.has(a); a = parentOf.value.get(a) ?? '') {
      seen.add(a)
      if (listed.has(a)) return `${titleOf(id)} is inside ${titleOf(a)}, which already includes it: remove one before saving.`
    }
  }
  return null
}

/** Explicit node ids of a composition that are not in the tree (Go rejects them). */
function missingIn(c: BuildComposition): string[] {
  const known = new Set(flatTree.value.map((n) => n.id))
  return c.selection.nodeIds.filter((id) => !known.has(id))
}

function removeMissing(c: BuildComposition): void {
  const missing = new Set(missingIn(c))
  c.selection.nodeIds = c.selection.nodeIds.filter((id) => !missing.has(id))
  touch()
}

/** Export profiles that use each composition (a used composition cannot be deleted). */
const usedBy = computed<Map<string, string[]>>(() => {
  const out = new Map<string, string[]>()
  for (const p of workspace.manifest?.exportProfiles ?? []) {
    out.set(p.compositionId, [...(out.get(p.compositionId) ?? []), p.name])
  }
  return out
})

function touch(): void {
  edits++
  dirty.value = true
}

function addComposition(): void {
  const c: BuildComposition = {
    id: newUlid(),
    name: `Composition ${draft.value.length + 1}`,
    mode: 'merged',
    selection: { strategy: 'all', nodeIds: [], respectExcludeFlag: true },
  }
  draft.value.push(c)
  selectedId.value = c.id
  touch()
}

function duplicateComposition(c: BuildComposition): void {
  const [copy] = clone([c])
  if (!copy) return
  copy.id = newUlid()
  copy.name = `${c.name} (copy)`
  draft.value.splice(draft.value.indexOf(c) + 1, 0, copy)
  selectedId.value = copy.id
  touch()
}

function deleteComposition(id: string): void {
  if (pendingDelete.value !== id) {
    pendingDelete.value = id
    return
  }
  pendingDelete.value = null
  const i = draft.value.findIndex((c) => c.id === id)
  if (i < 0) return
  draft.value.splice(i, 1)
  selectedId.value = draft.value[Math.min(i, draft.value.length - 1)]?.id ?? null
  touch()
}

function setMode(c: BuildComposition, mode: string): void {
  c.mode = mode
  touch()
}

function setStrategy(c: BuildComposition, strategy: string): void {
  c.selection.strategy = strategy
  touch()
}

const nodeToAdd = ref('')
function addNode(c: BuildComposition): void {
  if (!nodeToAdd.value) return
  c.selection.nodeIds.push(nodeToAdd.value)
  nodeToAdd.value = ''
  touch()
}

function moveNode(c: BuildComposition, i: number, delta: -1 | 1): void {
  const ids = c.selection.nodeIds
  const j = i + delta
  if (j < 0 || j >= ids.length) return
  const a = ids[i] as string
  ids[i] = ids[j] as string
  ids[j] = a
  touch()
}

function removeNode(c: BuildComposition, i: number): void {
  c.selection.nodeIds.splice(i, 1)
  touch()
}

const canSave = computed(() => dirty.value && !saving.value && problems.value.size === 0)

async function save(): Promise<void> {
  if (!canSave.value) return
  saving.value = true
  const sent = edits
  try {
    // Plain JSON DTOs; the generated class type only adds a convertValues helper.
    await ProjectBridge.SaveCompositions(clone(draft.value) as unknown as models.BuildComposition[])
    // Keep the saved draft on screen: the manifest-updated event (which may already have come)
    // brings the same list, and resetting now could flash the old one until it arrives.
    // An edit made while the save ran was not sent: the draft stays dirty then.
    if (edits === sent) {
      dirty.value = false
      pendingDelete.value = null
    }
  } catch (e) {
    workspace.lastError = toBridgeError(e)
  } finally {
    saving.value = false
  }
}

function revert(): void {
  resetDraft()
}
</script>

<template>
  <section
    class="luz-compositions"
    data-testid="luz-compositions"
    aria-label="Compositions"
  >
    <header class="luz-compositions__header">
      <h2>Compositions</h2>
      <span
        v-if="dirty"
        class="luz-compositions__dirty"
        data-testid="luz-compositions-dirty"
      >Unsaved changes</span>
      <button
        type="button"
        data-testid="luz-compositions-revert"
        :disabled="!dirty || saving"
        @click="revert"
      >
        Revert
      </button>
      <button
        type="button"
        class="luz-compositions__primary"
        data-testid="luz-compositions-save"
        :disabled="!canSave"
        @click="save"
      >
        {{ saving ? 'Saving…' : 'Save' }}
      </button>
    </header>

    <div class="luz-compositions__body">
      <nav
        class="luz-compositions__list"
        aria-label="Composition list"
      >
        <ul role="listbox">
          <li
            v-for="c in draft"
            :key="c.id"
            role="option"
            :aria-selected="c.id === selectedId"
            :class="{ 'is-selected': c.id === selectedId, 'has-problem': problems.has(c.id) }"
            data-testid="luz-composition-item"
            @click="selectedId = c.id"
          >
            {{ c.name || 'Untitled' }}
          </li>
        </ul>
        <button
          type="button"
          data-testid="luz-composition-add"
          @click="addComposition"
        >
          + New composition
        </button>
      </nav>

      <div
        v-if="selected"
        class="luz-compositions__form"
        data-testid="luz-composition-form"
      >
        <label class="luz-compositions__field">
          <span>Name</span>
          <input
            v-model="selected.name"
            type="text"
            data-testid="luz-composition-name"
            @input="touch"
          >
        </label>

        <fieldset class="luz-compositions__field">
          <legend>Output</legend>
          <label
            v-for="m in MODES"
            :key="m"
          >
            <input
              type="radio"
              :name="`${radioName}-mode`"
              :value="m"
              :checked="selected.mode === m"
              :data-testid="`luz-composition-mode-${m}`"
              @change="setMode(selected, m)"
            >
            {{ MODE_LABELS[m] }}
          </label>
        </fieldset>

        <fieldset class="luz-compositions__field">
          <legend>Contents</legend>
          <label
            v-for="s in STRATEGIES"
            :key="s"
          >
            <input
              type="radio"
              :name="`${radioName}-strategy`"
              :value="s"
              :checked="selected.selection.strategy === s"
              :data-testid="`luz-composition-strategy-${s}`"
              @change="setStrategy(selected, s)"
            >
            {{ STRATEGY_LABELS[s] }}
          </label>
          <label>
            <input
              v-model="selected.selection.respectExcludeFlag"
              type="checkbox"
              data-testid="luz-composition-respect-exclude"
              @change="touch"
            >
            Leave out nodes marked “exclude from default build”
          </label>
        </fieldset>

        <fieldset
          v-if="selected.selection.strategy === 'explicit'"
          class="luz-compositions__field"
        >
          <legend>Chosen nodes</legend>
          <ol
            class="luz-compositions__nodes"
            data-testid="luz-composition-nodes"
          >
            <li
              v-for="(id, i) in selected.selection.nodeIds"
              :key="`${id}-${i}`"
              data-testid="luz-composition-node"
            >
              <span class="luz-compositions__node-title">{{ titleOf(id) }}</span>
              <button
                type="button"
                :aria-label="`Move ${titleOf(id)} up`"
                :disabled="i === 0"
                data-testid="luz-composition-node-up"
                @click="moveNode(selected, i, -1)"
              >
                ↑
              </button>
              <button
                type="button"
                :aria-label="`Move ${titleOf(id)} down`"
                :disabled="i === selected.selection.nodeIds.length - 1"
                data-testid="luz-composition-node-down"
                @click="moveNode(selected, i, 1)"
              >
                ↓
              </button>
              <button
                type="button"
                :aria-label="`Remove ${titleOf(id)}`"
                data-testid="luz-composition-node-remove"
                @click="removeNode(selected, i)"
              >
                ×
              </button>
            </li>
          </ol>
          <div class="luz-compositions__add-node">
            <select
              v-model="nodeToAdd"
              aria-label="Node to add"
              data-testid="luz-composition-node-select"
            >
              <option value="">
                Choose a node…
              </option>
              <option
                v-for="n in flatTree"
                :key="n.id"
                :value="n.id"
              >
                {{ indent(n.depth) }}{{ n.title }}{{ n.excluded ? ' (excluded)' : '' }}
              </option>
            </select>
            <button
              type="button"
              data-testid="luz-composition-node-add"
              :disabled="!nodeToAdd"
              @click="addNode(selected)"
            >
              Add
            </button>
          </div>
        </fieldset>

        <p
          v-if="problems.get(selected.id)"
          class="luz-compositions__problem"
          role="alert"
          data-testid="luz-composition-problem"
        >
          {{ problems.get(selected.id) }}
        </p>

        <section
          class="luz-compositions__preview"
          data-testid="luz-composition-preview"
          aria-label="Build order preview"
        >
          <h3>Build order (preview)</h3>
          <p
            v-if="resolution && resolution.missing.length > 0"
            class="luz-compositions__problem"
          >
            {{ resolution.missing.length }} chosen node(s) no longer exist.
            <button
              type="button"
              data-testid="luz-composition-remove-missing"
              @click="removeMissing(selected)"
            >
              Remove missing
            </button>
          </p>
          <template v-if="resolution">
            <div
              v-for="(unit, ui) in resolution.units"
              :key="ui"
              class="luz-compositions__unit"
              data-testid="luz-composition-unit"
            >
              <h4 v-if="unit.rootId">
                {{ unit.rootTitle }}
              </h4>
              <ol v-if="unit.nodes.length > 0">
                <li
                  v-for="n in unit.nodes"
                  :key="n.id"
                  :style="{ paddingLeft: `${n.depth * 14}px` }"
                  data-testid="luz-composition-preview-node"
                >
                  {{ n.title }}
                </li>
              </ol>
              <p
                v-else
                class="luz-compositions__empty"
              >
                Nothing to build.
              </p>
            </div>
            <p
              v-if="resolution.units.length === 0"
              class="luz-compositions__empty"
            >
              Nothing to build.
            </p>
          </template>
        </section>

        <footer class="luz-compositions__footer">
          <button
            type="button"
            data-testid="luz-composition-duplicate"
            @click="duplicateComposition(selected)"
          >
            Duplicate
          </button>
          <button
            type="button"
            data-testid="luz-composition-delete"
            :disabled="usedBy.has(selected.id)"
            :title="usedBy.has(selected.id) ? `Used by export profile(s): ${usedBy.get(selected.id)?.join(', ')}` : ''"
            @click="deleteComposition(selected.id)"
          >
            {{ pendingDelete === selected.id ? 'Click again to delete' : 'Delete' }}
          </button>
          <span
            v-if="usedBy.has(selected.id)"
            class="luz-compositions__hint"
            data-testid="luz-composition-used-by"
          >Used by: {{ usedBy.get(selected.id)?.join(', ') }}</span>
        </footer>
      </div>
      <p
        v-else
        class="luz-compositions__empty"
      >
        No compositions yet.
      </p>
    </div>
  </section>
</template>

<style scoped>
.luz-compositions {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  color: var(--luz-fg);
  font-size: 13px;
}

.luz-compositions__header {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--luz-border);
}

.luz-compositions__header h2 {
  margin: 0 auto 0 0;
  font-size: 14px;
}

.luz-compositions__dirty,
.luz-compositions__hint,
.luz-compositions__empty {
  color: var(--luz-fg-muted);
}

.luz-compositions button,
.luz-compositions select,
.luz-compositions input[type='text'] {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-compositions button:disabled {
  opacity: 0.4;
}

.luz-compositions__primary:not(:disabled) {
  border-color: var(--luz-focus-ring);
}

.luz-compositions__body {
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}

.luz-compositions__list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 200px;
  padding: 8px;
  border-right: 1px solid var(--luz-border);
  overflow: auto;
}

.luz-compositions__list ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-compositions__list li {
  padding: 4px 8px;
  border-radius: 4px;
  cursor: pointer;
}

.luz-compositions__list li.is-selected {
  background: var(--luz-bg-activity);
}

.luz-compositions__list li.has-problem::after {
  content: ' ⚠';
}

.luz-compositions__form {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  overflow: auto;
}

.luz-compositions__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin: 0;
  border: 0;
  padding: 0;
}

.luz-compositions__field legend {
  margin-bottom: 4px;
  font-weight: 600;
}

.luz-compositions__nodes {
  margin: 0;
  padding-left: 20px;
}

.luz-compositions__nodes li {
  display: flex;
  align-items: center;
  gap: 4px;
}

.luz-compositions__node-title {
  flex: 1 1 auto;
}

.luz-compositions__add-node {
  display: flex;
  gap: 4px;
}

.luz-compositions__problem {
  margin: 0;
  color: var(--luz-danger, #e5534b);
}

.luz-compositions__preview h3,
.luz-compositions__preview h4 {
  margin: 0 0 4px;
  font-size: 13px;
}

.luz-compositions__preview ol {
  margin: 0 0 8px;
  padding-left: 20px;
}

.luz-compositions__footer {
  display: flex;
  align-items: center;
  gap: 8px;
}
</style>
