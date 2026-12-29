<script setup lang="ts">
// The text of one footnote, beside its marker (LW-093). Enter and Escape end the edit, and so does a
// click in the chapter; a note left empty goes away.
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useTemplateRef } from 'vue'
import { toggleMark } from '@tiptap/pm/commands'
import type { EditorView } from '@tiptap/pm/view'
import type { Editor } from '@tiptap/vue-3'
import { createNoteEditor, findFootnote, leaveFootnote, type NoteEditor } from '../../editor/commands/footnote'
import { linkAt, type LinkName } from '../../editor/links'

const props = defineProps<{ editor: Editor; noteId: string }>()
const emit = defineEmits<{ close: []; link: [name: LinkName, view: EditorView] }>()

// The chapter's editor is gone from the props when the tab closes.
const chapter = props.editor
const id = props.noteId

const box = useTemplateRef<HTMLElement>('box')
const text = useTemplateRef<HTMLElement>('text')
const note = shallowRef<NoteEditor | null>(null)
const tick = ref(0)
let open = true

function leave(goOn: boolean): void {
  if (!open) return
  open = false
  const tr = leaveFootnote(chapter.state, id, goOn)
  if (tr.docChanged || goOn) chapter.view.dispatch(tr)
  if (goOn) chapter.view.focus()
  emit('close')
}

function remove(): void {
  const found = findFootnote(chapter.state.doc, id)
  if (found) chapter.view.dispatch(chapter.state.tr.delete(found.pos, found.pos + found.node.nodeSize))
  chapter.view.focus()
}

const place = reactive({ left: '0px', top: '0px' })

/** Under the marker, or above it when there is no room, and always in sight. */
function move(): void {
  const parent = box.value?.offsetParent?.getBoundingClientRect()
  const area = chapter.view.dom.parentElement?.getBoundingClientRect()
  const found = findFootnote(chapter.state.doc, id)
  const marker = found && chapter.view.nodeDOM(found.pos)
  if (!box.value || !parent || !area || !(marker instanceof HTMLElement)) return
  const at = marker.getBoundingClientRect()
  const { offsetWidth: width, offsetHeight: height } = box.value
  const within = (value: number, low: number, high: number): number => Math.max(low, Math.min(value, high))
  const under = at.bottom + 6 + height <= area.bottom
  place.left = `${within(at.left - 24, area.left + 8, area.right - width - 24) - parent.left}px`
  place.top = `${within(under ? at.bottom + 6 : at.top - 6 - height, area.top + 8, area.bottom - height - 8) - parent.top}px`
}

function sync(): void {
  if (!open || !note.value) return
  if (note.value.sync()) return move()
  open = false
  // Undo in the note can take the note away; the focus would go with it.
  if (box.value?.contains(document.activeElement)) chapter.view.focus()
  emit('close')
}

// The chapter may be in the middle of a change or a click: an empty note that goes away would move what
// the author is clicking on. Not when the focus has come back, as after a click on this note's marker.
let pressing = false
const onPress = (): void => void (pressing = true)
const leaveIfChapterHasFocus = (): void => {
  if (chapter.view.hasFocus()) leave(false)
}
function onChapterFocus(): void {
  if (!pressing) queueMicrotask(() => open && leaveIfChapterHasFocus())
}
function onRelease(): void {
  pressing = false
  setTimeout(() => open && leaveIfChapterHasFocus()) // after the click event
}

const observer = 'ResizeObserver' in window ? new ResizeObserver(move) : null

onMounted(() => {
  note.value = createNoteEditor(
    text.value!,
    { view: chapter.view, undo: () => chapter.commands.undo(), redo: () => chapter.commands.redo() },
    id,
    { done: () => leave(true), update: () => (tick.value += 1) },
  )
  if (!note.value) return emit('close')
  chapter.on('transaction', sync)
  chapter.on('focus', onChapterFocus)
  chapter.view.dom.addEventListener('pointerdown', onPress)
  window.addEventListener('mouseup', onRelease)
  const area = chapter.view.dom.parentElement
  area?.addEventListener('scroll', move)
  if (area) observer?.observe(area)
  move()
  note.value.view.focus()
})

onBeforeUnmount(() => {
  open = false
  chapter.off('transaction', sync)
  chapter.off('focus', onChapterFocus)
  chapter.view.dom?.removeEventListener('pointerdown', onPress)
  window.removeEventListener('mouseup', onRelease)
  observer?.disconnect()
  chapter.view.dom?.parentElement?.removeEventListener('scroll', move)
  note.value?.view.destroy()
})

const MARKS = [
  { name: 'bold', label: 'Bold (Ctrl+B)', text: 'B' },
  { name: 'italic', label: 'Italic (Ctrl+I)', text: 'I' },
  { name: 'underline', label: 'Underline (Ctrl+U)', text: 'U' },
] as const
const LINKS = [
  { name: 'externalLink', label: 'Link to a site or mail address', text: 'Link' },
  { name: 'crossRef', label: 'Cross-reference to another place of the book', text: 'Ref' },
] as const

const active = computed(() => {
  void tick.value
  const state = note.value?.view.state
  const on = new Set<string>()
  if (!state) return on
  const { empty, from, to, $from } = state.selection
  for (const { name } of MARKS) {
    const type = state.schema.marks[name]!
    if (empty ? type.isInSet(state.storedMarks ?? $from.marks()) : state.doc.rangeHasMark(from, to, type)) on.add(name)
  }
  for (const { name } of LINKS) if (linkAt(state, name)?.attrs) on.add(name)
  return on
})

function toggle(name: string): void {
  const view = note.value!.view
  toggleMark(view.state.schema.marks[name]!)(view.state, view.dispatch)
  view.focus()
}

defineExpose({ leave, focus: () => note.value?.view.focus() })
</script>

<template>
  <div
    ref="box"
    class="luz-footnote-popover"
    role="group"
    aria-label="Footnote"
    data-testid="luz-footnote-popover"
    :style="place"
  >
    <div
      ref="text"
      class="luz-footnote-popover__text"
    />
    <div class="luz-footnote-popover__bar">
      <button
        v-for="m in MARKS"
        :key="m.name"
        type="button"
        :data-testid="`luz-footnote-${m.name}`"
        :title="m.label"
        :aria-label="m.label"
        :aria-pressed="active.has(m.name)"
        @mousedown.prevent
        @click="toggle(m.name)"
      >
        {{ m.text }}
      </button>
      <button
        v-for="l in LINKS"
        :key="l.name"
        type="button"
        :data-testid="`luz-footnote-${l.name}`"
        :title="l.label"
        :aria-label="l.label"
        :aria-pressed="active.has(l.name)"
        @mousedown.prevent
        @click="emit('link', l.name, note!.view)"
      >
        {{ l.text }}
      </button>
      <span class="luz-footnote-popover__gap" />
      <button
        type="button"
        data-testid="luz-footnote-remove"
        @mousedown.prevent
        @click="remove"
      >
        Remove note
      </button>
      <button
        type="button"
        data-testid="luz-footnote-done"
        title="Back to the text (Enter)"
        @mousedown.prevent
        @click="leave(true)"
      >
        Done
      </button>
    </div>
  </div>
</template>

<style scoped>
.luz-footnote-popover {
  position: absolute;
  z-index: 5;
  box-sizing: border-box;
  width: 380px;
  max-width: calc(100% - 32px);
  border: 1px solid var(--luz-border);
  border-radius: 6px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  box-shadow: 0 4px 16px rgb(0 0 0 / 30%);
}

.luz-footnote-popover__text :deep(.luz-footnote-text) {
  min-height: 4.5em;
  max-height: 180px;
  padding: 10px 12px;
  overflow: auto;
  outline: none;
  font-size: 14px;
  line-height: 1.5;
  overflow-wrap: anywhere;
  white-space: pre-wrap;
}

.luz-footnote-popover:focus-within {
  border-color: var(--luz-focus-ring);
}

.luz-footnote-popover__bar {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 6px 8px;
  border-top: 1px solid var(--luz-border);
}

.luz-footnote-popover__gap {
  flex: 1 1 auto;
}

.luz-footnote-popover__bar button {
  padding: 2px 8px;
  border: 1px solid transparent;
  border-radius: 4px;
  background: transparent;
  color: inherit;
  font: inherit;
  font-size: 13px;
  cursor: pointer;
}

.luz-footnote-popover__bar button:is(:hover, [aria-pressed='true']) {
  background: var(--luz-bg-activity);
}

.luz-footnote-popover__bar button:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}
</style>
