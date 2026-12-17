<script setup lang="ts">
// Formatting toolbar of a node editor: block type, inline marks, lists, quote, undo/redo, and the
// save state on the right. Buttons reflect the selection (aria-pressed) and run TipTap commands.
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import type { Editor } from '@tiptap/vue-3'
import { ToolbarButton, ToolbarRoot, ToolbarSeparator } from 'reka-ui'

const props = defineProps<{
  editor: Editor | null
  /** Save state text ("Saved", "Saving…", …). */
  state: string
}>()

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
]

const history: Action[] = [
  { id: 'undo', label: 'Undo (Ctrl+Z)', text: '↶', run: (e) => e.chain().focus().undo().run(), can: (e) => e.can().undo() },
  { id: 'redo', label: 'Redo (Ctrl+Shift+Z)', text: '↷', run: (e) => e.chain().focus().redo().run(), can: (e) => e.can().redo() },
]

function is(name: string): boolean {
  void tick.value
  return props.editor?.isActive(name) ?? false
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
      v-for="(group, gi) in [marks, blocks, history]"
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
  </ToolbarRoot>
</template>

<style scoped>
.luz-editor-toolbar {
  display: flex;
  align-items: center;
  gap: 2px;
  padding: 4px 8px;
  border-bottom: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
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
