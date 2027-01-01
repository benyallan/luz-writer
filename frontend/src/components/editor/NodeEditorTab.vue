<script lang="ts">
import { shallowReactive } from 'vue'

/** The selection of each tab when it was last on screen, by chapter and tab. A pane is mounted again
 *  when it is maximized, moved, or shows this tab again (LW-330). */
const selections = new Map<string, { from: number; to: number }>()

/** The panel that is open next to the text of each tab, for the same reason. */
type Side = 'inspector' | 'annotations'
const sides = shallowReactive(new Map<string, Side>())
</script>

<script setup lang="ts">
// `node-editor` tab (LW-092): edits one node document with TipTap. The content lives in the
// documents store, shared by every pane showing the node; this pane pushes its edits there and
// applies changes made elsewhere (another pane, a remote reload) while keeping its cursor.
import { computed, nextTick, onBeforeUnmount, shallowRef, useTemplateRef, watch } from 'vue'
import { ToolbarButton } from 'reka-ui'
import { Editor, EditorContent } from '@tiptap/vue-3'
import { closeHistory } from '@tiptap/pm/history'
import { TextSelection, type EditorState, type Transaction } from '@tiptap/pm/state'
import type { Node as PMNode, ResolvedPos } from '@tiptap/pm/model'
import type { EditorView } from '@tiptap/pm/view'
import { createSchemaExtensions, fromEditorContent, toEditorContent, type CrossRefNavigation } from '../../editor/schema'
import { brokenRefsPlugin, checkRefs, linkAt, removeLink, setLink, type LinkName, type LinkTarget } from '../../editor/links'
import { hasAnchorRequest, placeOfCursor, revealAnchor, scrollToAnchor, scrollToPos, takeAnchor } from '../../editor/revealAnchor'
import { useSyncGroup } from '../../composables/useSyncGroup'
import { docOf, placedAnnotations, useDocumentsStore, type DocJSON } from '../../stores/documents'
import { useWorkspaceStore } from '../../stores/workspace'
import { useAnchorsStore } from '../../stores/anchors'
import { findChapter, openAt, takeFocus, wantsFocus } from '../../layout/openChapter'
import { insertFootnote, openFootnotePlugin, selectedFootnote } from '../../editor/commands/footnote'
import type { TabComponentProps } from '../layout/tabRegistry'
import { checkComments, commentMarksPlugin, commentPlace, highlightPlugin } from '../../editor/annotations'
import AnnotationsPanel from '../annotations/AnnotationsPanel.vue'
import { isPending } from '../annotations/list'
import InspectorPanel from '../inspector/InspectorPanel.vue'
import CrossRefDialog from './CrossRefDialog.vue'
import EditorToolbar from './EditorToolbar.vue'
import FootnotePopover from './FootnotePopover.vue'
import LinkDialog from './LinkDialog.vue'

const props = defineProps<TabComponentProps>()

const documents = useDocumentsStore()
const workspace = useWorkspaceStore()
const anchors = useAnchorsStore()
const nodeId = props.tab.targetId
const entry = documents.acquire(nodeId)

/** Identifies this pane's edits in the shared entry. */
const sourceId = `${props.groupId}:${props.tab.id}:${Math.random().toString(36).slice(2, 10)}`

const selectionKey = `${nodeId}:${props.tab.id}`

const editor = shallowRef<Editor | null>(null)
let applying = false

const sync = useSyncGroup(props.groupId, (place) => {
  if (!editor.value) return
  if (place.nodeId === nodeId) scrollToPos(editor.value, place.pos)
  else if (place.anchorId) scrollToAnchor(editor.value, place.anchorId)
})

/** Only for the author's own cursor: a change made in another pane moves this one too. */
function followCursor({ editor: ed }: { editor: Pick<Editor, 'state' | 'view'> }): void {
  const place = ed.view.hasFocus() ? placeOfCursor(ed.state) : null
  if (place) sync.enter({ nodeId, ...place })
}

/** What had the focus when the tab opened; a chapter may take a while to load. */
const focusedAtOpen = document.activeElement

/** Whether the author has gone to another field since: opening at an anchor must not take it. */
function focusMoved(): boolean {
  const now = document.activeElement
  return now !== null && now !== document.body && now !== focusedAtOpen
}

function createEditor(content: DocJSON): Editor {
  return new Editor({
    extensions: createSchemaExtensions({ documentId: nodeId, onNavigate: navigate }),
    content: toEditorContent(content),
    editorProps: { attributes: { class: 'luz-node-editor__content', 'data-testid': 'luz-node-editor-content' } },
    onSelectionUpdate: followCursor,
    onFocus: followCursor,
    onUpdate: ({ editor: ed }) => {
      if (applying) return
      const stored = entry.document ? docOf(entry.document) : undefined
      documents.update(nodeId, fromEditorContent(ed.getJSON(), stored) as DocJSON, sourceId)
    },
  })
}

/** Whether the editor already shows `content`. Not for content the schema cannot read. */
function shows(ed: Editor, content: DocJSON): boolean {
  try {
    return ed.schema.nodeFromJSON(toEditorContent(content)).content.eq(ed.state.doc.content)
  } catch {
    return false
  }
}

/** Selects a range of the text that is in the page, clamped to the text there is. */
function select(ed: Editor, from: number, to: number): void {
  const { doc } = ed.state
  const at = (pos: number): ResolvedPos => {
    const $pos = doc.resolve(Math.min(pos, doc.content.size))
    // The text of a footnote is not in the page: after its marker.
    return $pos.parent.type.name === 'footnote' ? doc.resolve($pos.after()) : $pos
  }
  const sel = TextSelection.between(at(from), at(to))
  ed.view.dispatch(ed.state.tr.setSelection(sel))
}

/** Where a position of `old` is in `now`: what is after the part that differs moves with the text. */
function moveOf(old: PMNode, now: PMNode): (pos: number) => number {
  const start = old.content.findDiffStart(now.content)
  if (start === null) return (pos) => pos
  const { a, b } = old.content.findDiffEnd(now.content)!
  const overlap = Math.max(0, start - Math.min(a, b))
  return (pos) => (pos >= a + overlap && pos > start ? pos + b - a : Math.min(pos, Math.max(start, b + overlap)))
}

/**
 * Replaces the editor content with `content`, keeping the cursor at the same place in the text.
 * The same content again is left alone: replacing it would add an Undo step (LW-288).
 */
function applyContent(ed: Editor, content: DocJSON): void {
  if (shows(ed, content)) return
  const { doc: old, selection: { from, to } } = ed.state
  applying = true
  try {
    // One Undo takes back a text that Go sent, and nothing that is typed just before or after it. The
    // keys of another pane come one by one, and join like those typed here.
    const fromGo = entry.source === ''
    if (fromGo) ed.view.dispatch(closeHistory(ed.state.tr))
    ed.commands.setContent(toEditorContent(content), false)
    if (fromGo) ed.view.dispatch(closeHistory(ed.state.tr))
    const move = moveOf(old, ed.state.doc)
    select(ed, move(from), move(to))
  } finally {
    applying = false
  }
}

/** Resolves when a new editor is in the page, where it can scroll and have the focus: EditorContent
 *  puts it there one tick after its own render. */
async function inPage(): Promise<void> {
  await nextTick()
  await nextTick()
}

watch(
  () => [entry.status, entry.rev] as const,
  () => {
    if (entry.status !== 'ready' || !entry.document) return
    const content = docOf(entry.document)
    if (!editor.value) {
      editor.value = createEditor(content)
      editor.value.registerPlugin(brokenRefsPlugin(anchors.isBroken))
      editor.value.registerPlugin(highlightPlugin())
      editor.value.registerPlugin(commentMarksPlugin(hasOpenComment, showComment))
      // First, or Enter splits the paragraph.
      editor.value.registerPlugin(openFootnotePlugin(showFootnote), (own, others) => [own, ...others])
      const last = selections.get(selectionKey)
      if (last) select(editor.value, last.from, last.to)
      const anchorId = takeAnchor(props.tab.id)
      if (anchorId) void inPage().then(() => editor.value && revealAnchor(editor.value, anchorId, !focusMoved()))
      return
    }
    if (entry.source !== sourceId) applyContent(editor.value, content)
  },
  { immediate: true },
)

// Not while the project is being created: the editor is inert until then.
watch(
  () => editor.value !== null && !workspace.busy && wantsFocus(props.tab.id),
  async (ready) => {
    if (!ready) return
    await inPage()
    if (editor.value && takeFocus(props.tab.id)) editor.value.view.focus()
  },
  { immediate: true },
)

// This tab is asked for an anchor while it is open.
watch(
  () => editor.value !== null && hasAnchorRequest(props.tab.id),
  async (asked) => {
    if (!asked) return
    await nextTick()
    const anchorId = takeAnchor(props.tab.id)
    if (editor.value && anchorId) revealAnchor(editor.value, anchorId)
  },
)

watch(() => anchors.list, () => editor.value?.view.dispatch(checkRefs(editor.value.state)))

/** Goes to the target of a crossRef. */
function navigate({ nodeId: id, anchorId }: CrossRefNavigation): void {
  const chapter = findChapter(workspace.manifest?.tree ?? [], id)
  if (chapter && !anchors.isBroken(id, anchorId)) return openAt(chapter, anchorId)
  workspace.lastError = { code: 'ERR_VALIDATION_FAILED', message: 'The target of this reference no longer exists.' }
}

/** The footnote whose text is being edited. */
const noteId = shallowRef<string | null>(null)
const footnote = useTemplateRef<InstanceType<typeof FootnotePopover>>('footnote')

function showFootnote(id: string): void {
  if (id === noteId.value) return footnote.value?.focus()
  footnote.value?.leave(false)
  noteId.value = id
}

/** Opens the selected footnote, or makes one after the selection. */
function openFootnote(): void {
  if (!editor.value) return
  inspector.value?.flush()
  const chosen = selectedFootnote(editor.value.state)
  if (chosen) return showFootnote(chosen)
  footnote.value?.leave(false)
  const { state: now, view } = editor.value
  const made = insertFootnote(now)
  if (!made) return
  view.dispatch(made.tr)
  noteId.value = made.id
}

/** `view` is the editor the link is for: the chapter's, or that of a footnote. */
const dialog = shallowRef<{ name: LinkName; target: LinkTarget; view: EditorView } | null>(null)

function openDialog(name: LinkName, view = editor.value?.view): void {
  inspector.value?.flush()
  const target = view && linkAt(view.state, name)
  if (target) dialog.value = { name, target, view }
}

/** Closes the dialog and goes back to the text, with `change` made there. */
function closeDialog(change?: (state: EditorState) => Transaction): void {
  const view = dialog.value?.view
  dialog.value = null
  if (!view || view.isDestroyed) return
  if (change) view.dispatch(change(view.state))
  void nextTick(() => !view.isDestroyed && view.focus()) // no longer inert
}

const side = computed(() => sides.get(selectionKey))
const pending = computed(() => (entry.document ? placedAnnotations(entry.document).filter(isPending).length : 0))

const annotations = useTemplateRef<InstanceType<typeof AnnotationsPanel>>('annotations')

/** Opens the annotations, with a new comment for the place of the cursor. */
async function addComment(): Promise<void> {
  inspector.value?.flush()
  annotations.value?.flush()
  const place = editor.value && commentPlace(editor.value.state)
  if (place === null) return
  sides.set(selectionKey, 'annotations')
  await nextTick()
  annotations.value?.write(place)
}

function hasOpenComment(anchorId: string): boolean {
  return entry.document?.annotations?.some((a) => a.anchorId === anchorId && a.kind === 'comment' && !a.resolved) ?? false
}

async function showComment(anchorId: string): Promise<void> {
  inspector.value?.flush()
  sides.set(selectionKey, 'annotations')
  await nextTick()
  annotations.value?.goTo(anchorId)
}

// As text: a reload of the same comments changes nothing.
watch(() => entry.document?.annotations?.filter((a) => hasOpenComment(a.anchorId)).map((a) => a.anchorId).join('\n'), () => editor.value?.view.dispatch(checkComments(editor.value.state)))

const inspector = useTemplateRef<InstanceType<typeof InspectorPanel>>('inspector')

/** A button of the toolbar leaves the focus where it is, so a field of the Inspector does not know
 *  that the author is done with it. */
function onMouseDown(e: MouseEvent): void {
  if (!(e.target as Element).closest('[data-testid="luz-inspector"]')) inspector.value?.flush()
}

function toggle(panel: Side): void {
  inspector.value?.flush()
  annotations.value?.flush()
  if (side.value === panel) sides.delete(selectionKey)
  else sides.set(selectionKey, panel)
}

const state = computed<string>(() => {
  if (entry.status === 'loading') return 'Loading…'
  if (entry.saving) return 'Saving…'
  if (entry.dirty) return 'Unsaved changes'
  return 'Saved'
})

onBeforeUnmount(() => {
  footnote.value?.leave(false)
  inspector.value?.flush()
  annotations.value?.flush()
  if (editor.value) {
    const { from, to } = editor.value.state.selection
    selections.set(selectionKey, { from, to })
  }
  editor.value?.destroy()
  editor.value = null
  void documents.release(nodeId)
})
</script>

<template>
  <!-- Inert while a project is being opened, created or closed: what is typed after the last save
       would go away with this project (LW-277). -->
  <section
    class="luz-node-editor"
    :inert="workspace.busy || undefined"
    data-testid="luz-node-editor"
    :data-node-id="nodeId"
    @mousedown.capture="onMouseDown"
  >
    <EditorToolbar
      :editor="editor"
      :state="state"
      @link="openDialog($event)"
      @footnote="openFootnote"
      @comment="addComment"
    >
      <template #end>
        <ToolbarButton
          class="luz-node-editor__inspect"
          data-testid="luz-toggle-annotations"
          title="Comments, and suggestions of plugins"
          :aria-pressed="side === 'annotations'"
          @mousedown.prevent
          @click="toggle('annotations')"
        >
          Annotations{{ pending ? ` (${pending})` : '' }}
        </ToolbarButton>
        <ToolbarButton
          class="luz-node-editor__inspect"
          data-testid="luz-toggle-inspector"
          title="Properties of the paragraph and of the selected text"
          :aria-pressed="side === 'inspector'"
          @mousedown.prevent
          @click="toggle('inspector')"
        >
          Properties
        </ToolbarButton>
      </template>
    </EditorToolbar>

    <div
      v-if="entry.conflict"
      class="luz-node-editor__conflict"
      role="alert"
      data-testid="luz-node-editor-conflict"
    >
      <span>This text was changed {{ entry.conflictAgain ? 'again ' : '' }}in another window.</span>
      <button
        type="button"
        data-testid="luz-conflict-keep-mine"
        @click="documents.keepMine(nodeId)"
      >
        Keep mine
      </button>
      <button
        type="button"
        data-testid="luz-conflict-load-theirs"
        @click="documents.loadTheirs(nodeId)"
      >
        Load theirs
      </button>
    </div>

    <div
      v-if="entry.status === 'error'"
      class="luz-node-editor__error"
      role="alert"
      data-testid="luz-node-editor-error"
    >
      <code>{{ entry.error?.code }}</code> {{ entry.error?.message }}
    </div>
    <p
      v-else-if="entry.status === 'loading'"
      class="luz-node-editor__loading"
      data-testid="luz-node-editor-loading"
    >
      Loading…
    </p>

    <div
      v-if="editor"
      class="luz-node-editor__body"
    >
      <EditorContent
        class="luz-node-editor__scroll"
        :editor="editor"
      />
      <FootnotePopover
        v-if="noteId"
        :key="noteId"
        ref="footnote"
        :editor="editor"
        :note-id="noteId"
        @link="openDialog"
        @close="noteId = null"
      />
      <InspectorPanel
        v-if="side === 'inspector'"
        ref="inspector"
        :editor="editor"
        @edit="openDialog($event)"
        @navigate="navigate"
      />
      <AnnotationsPanel
        v-if="side === 'annotations'"
        ref="annotations"
        :editor="editor"
        :node-id="nodeId"
        :source-id="sourceId"
      />
    </div>

    <LinkDialog
      v-if="dialog?.name === 'externalLink'"
      :target="dialog.target"
      @save="(attrs, text) => closeDialog((s) => setLink(s, 'externalLink', attrs, text))"
      @remove="closeDialog((s) => removeLink(s, 'externalLink'))"
      @close="closeDialog()"
    />
    <CrossRefDialog
      v-if="dialog?.name === 'crossRef'"
      :target="dialog.target"
      @save="(attrs, text) => closeDialog((s) => setLink(s, 'crossRef', attrs, text))"
      @remove="closeDialog((s) => removeLink(s, 'crossRef'))"
      @close="closeDialog()"
    />
  </section>
</template>

<style scoped>
.luz-node-editor {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.luz-node-editor__body {
  position: relative;
  display: flex;
  flex: 1 1 auto;
  min-height: 0;
}

.luz-node-editor__inspect {
  height: 26px;
  margin-left: 8px;
  padding: 0 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-node-editor__inspect[aria-pressed='true'] {
  background: var(--luz-bg-activity);
}

.luz-node-editor__inspect:focus-visible {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-node-editor__scroll {
  flex: 1 1 0;
  min-width: 0;
  overflow: auto;
  background: var(--luz-bg-activity);
}

.luz-node-editor__scroll :deep(.luz-node-editor__content) {
  /* The space around the page belongs to the text: a click there puts the cursor in the nearest line
     (LW-334). The page and its edges are painted below it. */
  --page: calc(720px + 2 * 24px);

  box-sizing: border-box;
  min-height: 100%;
  padding: 24px max(24px, calc((100% - 720px) / 2));
  background:
    linear-gradient(var(--luz-bg), var(--luz-bg)) center / var(--page) 100% no-repeat,
    linear-gradient(var(--luz-border), var(--luz-border)) center / calc(var(--page) + 2px) 100% no-repeat;
  outline: none;
  counter-reset: luz-footnote;
  font-size: 16px;
  line-height: 1.6;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content p) {
  margin: 0 0 0.8em;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content blockquote) {
  margin: 0 0 0.8em;
  padding-left: 1em;
  border-left: 3px solid var(--luz-border);
  color: var(--luz-fg-muted);
}

.luz-node-editor__scroll :deep(.luz-node-editor__content :is(ul, ol)) {
  margin: 0 0 0.8em;
  padding-left: 1.5em;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content table) {
  width: 100%;
  margin: 0 0 0.8em;
  border-collapse: collapse;
  table-layout: fixed;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content :is(td, th)) {
  position: relative;
  padding: 4px 8px;
  border: 1px solid var(--luz-border);
  text-align: left;
  vertical-align: top;
  overflow-wrap: break-word;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content th) {
  background: var(--luz-bg-subtle);
  font-weight: 600;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content :is(td, th) > p:last-child) {
  margin-bottom: 0;
}

/* Cells selected as a block (prosemirror-tables sets the class). */
.luz-node-editor__scroll :deep(.luz-node-editor__content .selectedCell) {
  outline: 2px solid var(--luz-focus-ring);
  outline-offset: -2px;
}

.luz-node-editor__scroll :deep(.luz-node-editor__content a) {
  color: var(--luz-accent);
}

.luz-node-editor__scroll :deep(.luz-node-editor__content [data-type='cross-ref']) {
  border-bottom: 1px dashed var(--luz-accent);
}

.luz-node-editor__scroll :deep(.luz-node-editor__content .luz-broken-ref) {
  background: color-mix(in srgb, var(--luz-danger) 15%, transparent);
  text-decoration: underline wavy var(--luz-danger);
}

.luz-node-editor__scroll :deep(.luz-annotated) {
  background: color-mix(in srgb, var(--luz-accent) 25%, transparent);
}

.luz-node-editor__scroll :deep(.luz-comment-mark) {
  display: inline-block;
  box-sizing: border-box;
  width: 9px;
  height: 8px;
  margin: 0 1px;
  border: 1px solid var(--luz-accent);
  border-radius: 3px 3px 3px 0;
  background: color-mix(in srgb, var(--luz-accent) 40%, transparent);
  vertical-align: super;
  cursor: pointer;
}

.luz-node-editor__scroll :deep(.luz-comment-mark:hover) {
  background: var(--luz-accent);
}

.luz-node-editor__scroll :deep(.luz-footnote) {
  padding: 0 2px;
  border-radius: 3px;
  color: var(--luz-accent);
  font-size: 0.75em;
  line-height: 1;
  cursor: pointer;
}

.luz-node-editor__scroll :deep(.luz-footnote)::after {
  content: counter(luz-footnote);
  counter-increment: luz-footnote;
}

.luz-node-editor__scroll :deep(.luz-footnote:is(:hover, .ProseMirror-selectednode)) {
  background: var(--luz-bg-activity);
}

.luz-node-editor__scroll :deep(.luz-footnote.ProseMirror-selectednode) {
  outline: 1px solid var(--luz-focus-ring);
}

.luz-node-editor__scroll :deep(.luz-footnote--empty) {
  background: color-mix(in srgb, var(--luz-danger) 15%, transparent);
  color: var(--luz-danger);
}

.luz-node-editor__conflict,
.luz-node-editor__error {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  border-bottom: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
  font-size: 13px;
}

.luz-node-editor__conflict button {
  padding: 2px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-node-editor__loading {
  padding: 24px;
  color: var(--luz-fg-muted);
}
</style>
