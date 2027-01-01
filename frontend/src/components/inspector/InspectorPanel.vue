<script setup lang="ts">
// The Inspector (LW-094): the properties of the block around the cursor and of the selected text,
// from the descriptors of Core and plugins. Each change is one edit of the document, so it is saved
// and undone like typing.
import { computed, onBeforeUnmount, ref, shallowRef, useTemplateRef, watch } from 'vue'
import type { EditorState, Transaction } from '@tiptap/pm/state'
import type { Editor } from '@tiptap/vue-3'
import type { ast } from '../../bridge'
import { findAnchor } from '../../editor/revealAnchor'
import { useDocumentsStore } from '../../stores/documents'
import type { LinkName } from '../../editor/links'
import type { CrossRefNavigation } from '../../editor/schema'
import InspectorField from './InspectorField.vue'
import LinkSection from './LinkSection.vue'
import { problemOf } from './rules'
import { useInspectorSchema } from './schema'
import { CORE, getValue, sameValue, type Attrs } from './storage'
import { blocksAt, setBlockValue, setSpanValue, spanAt } from './target'

const props = defineProps<{ editor: Editor }>()
const emit = defineEmits<{ edit: [name: LinkName]; navigate: [target: CrossRefNavigation] }>()

const schema = useInspectorSchema()
void schema.load()

const NAMES: Record<string, string> = { paragraph: 'Paragraph', heading: 'Heading', blockquote: 'Quote', semanticContainer: 'Container' }

const state = shallowRef(props.editor.state)
/** Which of the blocks around the cursor is shown; null is the innermost. */
const chosen = ref<number | null>(null)
/** Grows when the cursor moves: the fields then start again, without a refused value. */
const moves = ref(0)

const fields = useTemplateRef<InstanceType<typeof InspectorField>[]>('fields')

/** Stores a text that is still being typed in a field. */
function flush(): void {
  fields.value?.forEach((f) => f.flush())
}
onBeforeUnmount(useDocumentsStore().onBeforeFlush(flush))

const innermost = (s: EditorState): number => blocksAt(s).at(-1)?.pos ?? -1
let last = props.editor.state

/** Whether the author's cursor went to another place, and not only the text around it. */
function moved(tr: Transaction, now: EditorState): boolean {
  if (tr.docChanged) return tr.mapping.map(innermost(last)) !== innermost(now)
  return !last.selection.eq(now.selection)
}

function onTransaction({ transaction }: { transaction: Transaction }): void {
  const now = props.editor.state
  // The host puts in a text from elsewhere, and then the cursor where it was: the author did not move.
  if (transaction.getMeta('preventUpdate') === true) {
    state.value = now
    if (!transaction.docChanged) last = now
    return
  }
  const elsewhere = moved(transaction, now)
  last = now
  // Still with the old state: what was typed belongs to that block.
  if (elsewhere && !transaction.docChanged) flush()
  state.value = props.editor.state
  if (elsewhere) restart()
}
watch(() => props.editor, (ed, old) => {
  old?.off('transaction', onTransaction)
  ed.on('transaction', onTransaction)
  state.value = last = ed.state
}, { immediate: true })
onBeforeUnmount(() => props.editor.off('transaction', onTransaction))

const blocks = computed(() => blocksAt(state.value))
const blockIndex = computed(() => Math.min(chosen.value ?? Infinity, blocks.value.length - 1))
const block = computed(() => blocks.value[blockIndex.value] ?? null)
const span = computed(() => spanAt(state.value))
const excerpt = computed(() => {
  const text = block.value?.node.textBetween(0, block.value.node.content.size, ' ') ?? ''
  return text.length > 40 ? `${text.slice(0, 40)}…` : text
})

/** How deep in the document the shown block is; 0 when there is none. */
function depth(): number {
  return block.value ? state.value.doc.resolve(block.value.pos).depth + 1 : 0
}

/** Shows the block at the cursor; what is being typed goes away. */
function restart(): void {
  chosen.value = null
  moves.value += 1
}
defineExpose({ flush, depth, restart })

function choose(index: number): void {
  flush()
  chosen.value = index
  moves.value += 1
}

interface Group {
  key: string
  title: string
  properties: ast.PropertyDescriptor[]
}

/** The properties to show for `attrs`: Core first, then each plugin, by group. */
function groupsOf(target: 'block' | 'span', attrs: Attrs): Group[] {
  const all = (schema.descriptors ?? []).filter((d) => d.target === target)
  const visible = all.filter((d) => {
    const when = d.visibleWhen
    if (!when) return true
    const other = all.find((o) => o.key === when.key && o.namespace === d.namespace)
    return sameValue(getValue(attrs, other ?? { ...d, key: when.key, defaultValue: undefined }), when.equals)
  })
  const groups = new Map<string, Group>()
  for (const d of visible.sort((a, b) => Number(b.namespace === CORE) - Number(a.namespace === CORE))) {
    const key = `${d.namespace}/${d.group}`
    const group = groups.get(key) ?? { key, title: d.namespace === CORE ? d.group : `${d.group} (${d.namespace})`, properties: [] }
    group.properties.push(d)
    groups.set(key, group)
  }
  return [...groups.values()]
}

const sections = computed(() => [
  ...(block.value ? [{ target: 'block' as const, attrs: block.value.node.attrs, nodeType: block.value.node.type.name }] : []),
  ...(span.value ? [{ target: 'span' as const, attrs: span.value.attrs, nodeType: 'semanticSpan' }] : []),
].map((s) => ({ ...s, groups: groupsOf(s.target, s.attrs) })))

/** Two places of a chapter cannot have one anchor id: the editor would take it from the new one. */
function check(d: ast.PropertyDescriptor, value: unknown): string | null {
  const problem = problemOf(d, value)
  if (problem !== null || d.namespace !== CORE || d.key !== 'anchorId' || typeof value !== 'string') return problem
  return findAnchor(props.editor.state.doc, value) === null ? null : `“${value}” is already used in this chapter.`
}

function change(d: ast.PropertyDescriptor, value: unknown): void {
  const { view } = props.editor
  if (d.target === 'block' && block.value) view.dispatch(setBlockValue(view.state, block.value.pos, d, value))
  if (d.target === 'span' && span.value) view.dispatch(setSpanValue(view.state, span.value, d, value))
}
</script>

<template>
  <aside
    class="luz-inspector"
    aria-label="Properties"
    data-testid="luz-inspector"
  >
    <p
      v-if="schema.error && !schema.descriptors"
      role="alert"
      data-testid="luz-inspector-error"
    >
      The properties could not be loaded: {{ schema.error.message }}
      <button
        type="button"
        @click="schema.load()"
      >
        Try again
      </button>
    </p>
    <p
      v-else-if="schema.descriptors && sections.length === 0"
      class="luz-inspector__hint"
      data-testid="luz-inspector-empty"
    >
      Click in a paragraph, heading or quote to see its properties.
    </p>

    <template v-else-if="schema.descriptors">
      <section
        v-for="s in sections"
        :key="s.target"
        :data-testid="`luz-inspector-${s.target}`"
      >
        <template v-if="s.target === 'block'">
          <h2>
            <template
              v-for="(b, i) in blocks"
              :key="i"
            >
              <span
                v-if="i > 0"
                aria-hidden="true"
              > › </span>
              <button
                v-if="blocks.length > 1"
                type="button"
                data-testid="luz-inspector-choose"
                :aria-pressed="i === blockIndex"
                @click="choose(i)"
              >
                {{ NAMES[b.node.type.name] }}
              </button>
              <template v-else>
                {{ NAMES[b.node.type.name] }}
              </template>
            </template>
          </h2>
          <p class="luz-inspector__hint">
            {{ excerpt || 'No text yet' }}
          </p>
        </template>
        <h2 v-else>
          Selected text
        </h2>

        <div
          v-for="g in s.groups"
          :key="g.key"
          role="group"
          :aria-label="g.title"
        >
          <h3>{{ g.title }}</h3>
          <InspectorField
            v-for="d in g.properties"
            ref="fields"
            :key="`${moves}/${d.key}`"
            :descriptor="d"
            :value="getValue(s.attrs, d)"
            :node-type="s.nodeType"
            :check="(value) => check(d, value)"
            @change="change(d, $event)"
          />
        </div>
      </section>
    </template>

    <LinkSection
      :state="state"
      @edit="emit('edit', $event)"
      @navigate="emit('navigate', $event)"
    />
  </aside>
</template>

<style scoped>
.luz-inspector {
  flex: 0 0 240px;
  box-sizing: border-box;
  max-width: 50%;
  overflow: auto;
  padding: 12px;
  border-left: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
  font-size: 13px;
}

.luz-inspector h2 {
  margin: 0 0 4px;
  font-size: 13px;
}

.luz-inspector h2 button {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--luz-fg-muted);
  font: inherit;
  cursor: pointer;
}

.luz-inspector h2 button[aria-pressed='true'] {
  color: var(--luz-fg);
  text-decoration: underline;
}

.luz-inspector h3 {
  margin: 12px 0 8px;
  padding-bottom: 2px;
  border-bottom: 1px solid var(--luz-border);
  font-size: 12px;
}

.luz-inspector section + section {
  margin-top: 20px;
}

.luz-inspector__hint {
  margin: 0;
  color: var(--luz-fg-muted);
  overflow-wrap: anywhere;
}
</style>
