<script setup lang="ts">
// Formatting toolbar of a node editor: block type, inline marks, lists, quote, table, undo/redo, and
// the save state on the right. A second row has the table commands while the cursor is in a table. Buttons reflect the selection (aria-pressed) and run TipTap commands.
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { isInTable, selectedRect } from '@tiptap/pm/tables'
import type { Editor } from '@tiptap/vue-3'
import { canInsertFootnote, selectedFootnote } from '../../editor/commands/footnote'
import { commentPlace } from '../../editor/annotations'
import { linkAt, type LinkName } from '../../editor/links'
import { ToolbarButton, ToolbarRoot, ToolbarSeparator } from 'reka-ui'

const props = defineProps<{
  editor: Editor | null
  /** Save state text ("Saved", "Saving…", …). */
  state: string
}>()
const emit = defineEmits<{ link: [name: LinkName]; footnote: []; comment: [] }>()
defineSlots<{ end?: () => unknown }>()

// Re-render on every transaction so active states follow the selection.
const tick = ref(0)
function bump(): void {
  tick.value += 1
}
watch(
  () => props.editor,
  (ed, old) => {
    old?.off('transaction', bump)
    ed?.on('transaction', bump)
  },
  { immediate: true },
)
onBeforeUnmount(() => props.editor?.off('transaction', bump))

type Block = 'paragraph' | 'h1' | 'h2' | 'h3'

const block = computed<Block>(() => {
  void tick.value
  const ed = props.editor
  if (!ed) return 'paragraph'
  for (const level of [1, 2, 3] as const) if (ed.isActive('heading', { level })) return `h${level}`
  return 'paragraph'
})

function setBlock(value: string): void {
  const chain = props.editor?.chain().focus()
  if (!chain) return
  if (value === 'paragraph') chain.setParagraph().run()
  else chain.setHeading({ level: Number(value.slice(1)) as 1 | 2 | 3 }).run()
}

interface Action {
  id: string
  label: string
  text: string
  active?: () => boolean
  run: (ed: Editor) => void
  can?: (ed: Editor) => boolean
}

const marks: Action[] = [
  { id: 'bold', label: 'Bold (Ctrl+B)', text: 'B', active: () => is('bold'), run: (e) => e.chain().focus().toggleBold().run() },
  { id: 'italic', label: 'Italic (Ctrl+I)', text: 'I', active: () => is('italic'), run: (e) => e.chain().focus().toggleItalic().run() },
  { id: 'underline', label: 'Underline (Ctrl+U)', text: 'U', active: () => is('underline'), run: (e) => e.chain().focus().toggleMark('underline').run() },
  { id: 'strike', label: 'Strikethrough', text: 'S', active: () => is('strike'), run: (e) => e.chain().focus().toggleStrike().run() },
  { id: 'superscript', label: 'Superscript', text: 'x²', active: () => is('superscript'), run: (e) => e.chain().focus().toggleMark('superscript').run() },
  { id: 'subscript', label: 'Subscript', text: 'x₂', active: () => is('subscript'), run: (e) => e.chain().focus().toggleMark('subscript').run() },
]

const blocks: Action[] = [
  { id: 'bulletList', label: 'Bullet list', text: '•', active: () => is('bulletList'), run: (e) => e.chain().focus().toggleBulletList().run() },
  { id: 'orderedList', label: 'Numbered list', text: '1.', active: () => is('orderedList'), run: (e) => e.chain().focus().toggleOrderedList().run() },
  { id: 'blockquote', label: 'Quote', text: '❝', active: () => is('blockquote'), run: (e) => e.chain().focus().toggleBlockquote().run() },
  { id: 'insertTable', label: 'Insert table', text: '▦', run: (e) => e.chain().focus().insertTable({ rows: 3, cols: 3, withHeaderRow: true }).run(), can: (e) => e.can().insertTable() },
]

const links: Action[] = [
  { id: 'externalLink', label: 'Link to a site or mail address', text: 'Link', active: () => is('externalLink'), run: () => emit('link', 'externalLink'), can: (e) => linkAt(e.state, 'externalLink') !== null },
  { id: 'crossRef', label: 'Cross-reference to another place of the book', text: 'Ref', active: () => is('crossRef'), run: () => emit('link', 'crossRef'), can: (e) => linkAt(e.state, 'crossRef') !== null },
  { id: 'footnote', label: 'Footnote after the cursor or the selected text', text: 'Note', active: () => is('footnote'), run: () => emit('footnote'), can: (e) => selectedFootnote(e.state) !== null || canInsertFootnote(e.state) },
  { id: 'comment', label: 'Comment for yourself at the cursor; it is not exported', text: 'Comment', run: () => emit('comment'), can: (e) => commentPlace(e.state) !== null },
]

const table: Action[] = [
  { id: 'addRowBefore', label: 'Insert a row above', text: 'Row above', run: (e) => e.chain().focus().addRowBefore().run() },
  { id: 'addRowAfter', label: 'Insert a row below', text: 'Row below', run: (e) => e.chain().focus().addRowAfter().run() },
  { id: 'deleteRow', label: 'Delete the selected rows', text: 'Delete row', run: (e) => e.chain().focus().deleteRow().run() },
  { id: 'addColumnBefore', label: 'Insert a column to the left', text: 'Column left', run: (e) => e.chain().focus().addColumnBefore().run() },
  { id: 'addColumnAfter', label: 'Insert a column to the right', text: 'Column right', run: (e) => e.chain().focus().addColumnAfter().run() },
  { id: 'deleteColumn', label: 'Delete the selected columns', text: 'Delete column', run: (e) => e.chain().focus().deleteColumn().run() },
  { id: 'toggleHeaderRow', label: 'Use the first row as the header', text: 'Header row', active: hasHeaderRow, run: (e) => e.chain().focus().toggleHeaderRow().run() },
  { id: 'deleteTable', label: 'Delete the table', text: 'Delete table', run: (e) => e.chain().focus().deleteTable().run() },
]

const history: Action[] = [
  { id: 'undo', label: 'Undo (Ctrl+Z)', text: '↶', run: (e) => e.chain().focus().undo().run(), can: (e) => e.can().undo() },
  { id: 'redo', label: 'Redo (Ctrl+Shift+Z)', text: '↷', run: (e) => e.chain().focus().redo().run(), can: (e) => e.can().redo() },
]

function is(name: string): boolean {
  void tick.value
  return props.editor?.isActive(name) ?? false
}

const inTable = computed<boolean>(() => {
  void tick.value
  return props.editor ? isInTable(props.editor.state) : false
})

/** Whether every cell of the first row of the current table is a header cell. */
function hasHeaderRow(): boolean {
  void tick.value
  if (!inTable.value) return false
  let all = true
  selectedRect(props.editor!.state).table.firstChild!.forEach((cell) => (all = all && cell.type.name === 'tableHeader'))
  return all
}

function enabled(a: Action): boolean {
  void tick.value
  const ed = props.editor
  if (!ed) return false
  return a.can ? a.can(ed) : true
}

function run(a: Action): void {
  if (props.editor) a.run(props.editor)
}
</script>

<template>
  <ToolbarRoot
    class="luz-editor-toolbar"
    data-testid="luz-editor-toolbar"
    aria-label="Formatting"
  >
    <select
      class="luz-editor-toolbar__block"
      data-testid="luz-toolbar-block"
      aria-label="Block type"
      :value="block"
      :disabled="!editor"
      @change="setBlock(($event.target as HTMLSelectElement).value)"
    >
      <option value="paragraph">
        Paragraph
      </option>
      <option value="h1">
        Heading 1
      </option>
      <option value="h2">
        Heading 2
      </option>
      <option value="h3">
        Heading 3
      </option>
    </select>

    <template
      v-for="(group, gi) in [marks, links, blocks, history]"
      :key="gi"
    >
      <ToolbarSeparator class="luz-editor-toolbar__sep" />
      <ToolbarButton
        v-for="a in group"
        :key="a.id"
        class="luz-editor-toolbar__button"
        :class="`luz-editor-toolbar__button--${a.id}`"
        :data-testid="`luz-toolbar-${a.id}`"
        :aria-label="a.label"
        :title="a.label"
        :aria-pressed="a.active ? a.active() : undefined"
        :disabled="!enabled(a)"
        @mousedown.prevent
        @click="run(a)"
      >
        {{ a.text }}
      </ToolbarButton>
    </template>

    <span
      class="luz-editor-toolbar__state"
      data-testid="luz-editor-state"
    >{{ state }}</span>
    <slot name="end" />
  </ToolbarRoot>

  <ToolbarRoot
    v-if="inTable"
    class="luz-editor-toolbar luz-editor-toolbar--table"
    data-testid="luz-table-toolbar"
    aria-label="Table"
  >
    <ToolbarButton
      v-for="a in table"
      :key="a.id"
      class="luz-editor-toolbar__button"
      :data-testid="`luz-toolbar-${a.id}`"
      :aria-label="a.label"
      :title="a.label"
      :aria-pressed="a.active ? a.active() : undefined"
      @mousedown.prevent
      @click="run(a)"
    >
      {{ a.text }}
    </ToolbarButton>
  </ToolbarRoot>
</template>

<style scoped>
.luz-editor-toolbar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 2px;
  padding: 4px 8px;
  border-bottom: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
}

.luz-editor-toolbar--table {
  font-size: 12px;
}

.luz-editor-toolbar__block {
  height: 26px;
  margin-right: 4px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-editor-toolbar__sep {
  width: 1px;
  height: 18px;
  margin: 0 4px;
  background: var(--luz-border);
}

.luz-editor-toolbar__button {
  min-width: 26px;
  height: 26px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--luz-fg-muted);
  cursor: pointer;
}

.luz-editor-toolbar__button:hover:not(:disabled),
.luz-editor-toolbar__button[aria-pressed='true'] {
  background: var(--luz-bg-activity);
  color: var(--luz-fg);
}

.luz-editor-toolbar__button:disabled {
  opacity: 0.35;
  cursor: default;
}

.luz-editor-toolbar__button:focus-visible,
.luz-editor-toolbar__block:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-editor-toolbar__button--bold {
  font-weight: 700;
}

.luz-editor-toolbar__button--italic {
  font-style: italic;
}

.luz-editor-toolbar__button--underline {
  text-decoration: underline;
}

.luz-editor-toolbar__button--strike {
  text-decoration: line-through;
}

.luz-editor-toolbar__state {
  margin-left: auto;
  color: var(--luz-fg-muted);
  font-size: 12px;
}
</style>
