<script setup lang="ts">
// The annotations of the chapter in this tab: the comments of the author, who writes them here
// (LW-344), and the suggestions of plugins that wait for Accept or Reject (LW-096). Go makes that
// decision; the text comes back through the documents store, never from here. An annotation whose
// anchor is not in the text is not listed: Undo brings both back.
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useTemplateRef, watch } from 'vue'
import type { Transaction } from '@tiptap/pm/state'
import type { Editor } from '@tiptap/vue-3'
import { useLuzEvent, type ast } from '../../bridge'
import { anchorPositions, deleteAnchor, highlight, insertAnchor, placeOf } from '../../editor/annotations'
import { newUlid } from '../../utils/ulid'
import { scrollToPos } from '../../editor/revealAnchor'
import { useDocumentsStore } from '../../stores/documents'
import CommentForm from './CommentForm.vue'
import ProposalItem from './ProposalItem.vue'
import { isListed, isOwnComment, isPending, newComment } from './list'

const props = defineProps<{
  editor: Editor
  nodeId: string
  /** Names the edits of this tab in the store. */
  sourceId: string
}>()

const documents = useDocumentsStore()
const entry = computed(() => documents.get(props.nodeId))

/** Suggestions named by an event before the chapter with them is loaded again. */
const early = shallowRef<ast.Annotation[]>([])
useLuzEvent<{ nodeId?: unknown; proposal?: ast.Annotation } | null>('plugin:proposal-added', (payload) => {
  if (payload?.nodeId === props.nodeId && payload.proposal?.id) early.value = [...early.value, payload.proposal]
})
// A chapter that comes from Go has them.
watch(() => entry.value?.rev, () => {
  if (entry.value?.source === '') early.value = []
})

const doc = shallowRef(props.editor.state.doc)
/** Where the comment being written goes; null when there is none, -1 for the place of the cursor. */
const draftAt = ref<number | null>(null)
function onTransaction({ transaction }: { transaction: Transaction }): void {
  if (!transaction.docChanged) return
  doc.value = props.editor.state.doc
  if (draftAt.value === null) return
  const moved = transaction.mapping.mapResult(draftAt.value)
  // Its text is gone, or the whole text came from elsewhere: then where the cursor is.
  draftAt.value = moved.deletedAcross ? -1 : moved.pos
}
props.editor.on('transaction', onTransaction)

const anchors = computed(() => anchorPositions(doc.value))

const all = computed<ast.Annotation[]>(() => {
  const stored = entry.value?.document?.annotations ?? []
  const ids = new Set(stored.map((a) => a.id))
  return [...stored, ...early.value.filter((a) => !ids.has(a.id))]
    .filter((a) => isListed(a) && anchors.value.has(a.anchorId))
    .sort((x, y) => anchors.value.get(x.anchorId)! - anchors.value.get(y.anchorId)!)
})

const layers = computed(() => [...new Set(all.value.map((a) => a.layer))].sort())
const layer = ref('')
// The last annotation of the chosen layer is gone.
watch(layers, (now) => {
  if (!now.includes(layer.value)) layer.value = ''
})
/** The comment in the form of a new one, once it is stored: it is listed when the author is done. */
const stored = shallowRef<ast.Annotation | null>(null)
const shown = computed(() => all.value.filter((a) => a.id !== stored.value?.id && (layer.value === '' || a.layer === layer.value)))

/** "plugin:org.example.reviewer" is shown without its prefix. */
const nameOf = (id: string): string => id.replace(/^plugin:/, '')

function placeOfAnnotation(a: ast.Annotation) {
  const pos = anchors.value.get(a.anchorId)
  return pos === undefined ? null : placeOf(props.editor.state.doc, pos, a.originalText)
}

function show(a: ast.Annotation | null): void {
  if (!props.editor.isDestroyed) props.editor.view.dispatch(highlight(props.editor.state, a && placeOfAnnotation(a)))
}

/** Scrolls to the text of an annotation; the cursor stays where it is. */
function reveal(a: ast.Annotation): void {
  const place = placeOfAnnotation(a)
  if (place) scrollToPos(props.editor, place.from)
  show(a)
}

const busy = ref(false)
const problems = ref(new Map<string, string>())
const panel = useTemplateRef<HTMLElement>('panel')

async function resolve(a: ast.Annotation, accept: boolean): Promise<void> {
  if (busy.value) return
  busy.value = true
  const error = await documents.resolveProposal(props.nodeId, a.id, accept)
  busy.value = false
  if (error) {
    problems.value.set(a.id, explain(error, accept))
    return
  }
  problems.value.delete(a.id)
  show(null)
  // The button that had the focus is gone.
  await nextTick()
  if (document.activeElement === document.body) panel.value?.focus()
}

function explain(error: { code: string; message: string }, accept: boolean): string {
  if (error.code !== 'ERR_VALIDATION_FAILED') return error.message
  return accept
    ? 'This cannot be accepted: the text has changed since it was suggested. It stays here until you reject it or the text is as it was.'
    : 'This cannot be rejected: it is no longer waiting for a decision.'
}

const forms = useTemplateRef<InstanceType<typeof CommentForm>[]>('forms')
const draft = useTemplateRef<InstanceType<typeof CommentForm>>('draft')
/** The comment whose text is being changed. */
const editing = ref<string | null>(null)
const noText = ref(false)

/** Stores the comments that are still being written; their forms stay open. */
function flush(): void {
  draft.value?.flush()
  forms.value?.forEach((f) => f.flush())
}
onBeforeUnmount(documents.onBeforeFlush(flush))

function backToText(): void {
  props.editor.view.focus()
}

/** Starts a comment for the place `pos` of the text. */
async function write(pos: number): Promise<void> {
  layer.value = ''
  // A form that is open and empty starts again, with the focus.
  draftAt.value = null
  await nextTick() // the form that goes away may still store its text, in its own comment
  stored.value = null
  noText.value = false
  draftAt.value = pos
}

function closeDraft(): void {
  draftAt.value = null
  stored.value = null
}

function add(body: string, done: boolean): void {
  // Stored before, unless its place was deleted since.
  if (stored.value && anchors.value.has(stored.value.anchorId)) {
    change(stored.value, { body })
    if (!done) return
    closeDraft()
    backToText()
    return
  }
  const { state, view } = props.editor
  const anchorId = newUlid()
  const at = draftAt.value
  const tr = insertAnchor(state, at === null || at < 0 ? state.selection.from : at, anchorId)
  if (!tr) {
    noText.value = true
    return
  }
  const comment = newComment(anchorId, body)
  documents.annotate(props.nodeId, (now) => [...now, comment], props.sourceId)
  view.dispatch(tr)
  if (!done) {
    stored.value = comment
    return
  }
  closeDraft()
  backToText()
}

function cancelDraft(): void {
  const { state, view } = props.editor
  const tr = stored.value && deleteAnchor(state, stored.value.anchorId)
  closeDraft()
  if (tr) view.dispatch(tr)
  backToText()
}

function change(a: ast.Annotation, part: Partial<Pick<ast.Annotation, 'body' | 'resolved'>>): void {
  const now = documents.get(props.nodeId)?.document?.annotations?.find((x) => x.id === a.id)
  if (!now || Object.entries(part).every(([key, value]) => now[key as keyof typeof part] === value)) return
  documents.annotate(props.nodeId, (now) => now.map((x) => (x.id === a.id ? ({ ...x, ...part } as ast.Annotation) : x)), props.sourceId)
}

function rewrite(a: ast.Annotation, body: string, done: boolean): void {
  change(a, { body })
  if (!done) return
  editing.value = null
  backToText()
}

/** Another comment being changed is stored first. */
function startEdit(a: ast.Annotation): void {
  forms.value?.forEach((f) => f.flush())
  editing.value = a.id
}

/** Without its anchor a comment is not saved, and Undo brings it back. */
function remove(a: ast.Annotation, e: MouseEvent): void {
  // Not the second click of a double click: the next comment has come under the mouse by then.
  if (e.detail > 1) return
  const { state, view } = props.editor
  const shared = documents.get(props.nodeId)?.document?.annotations?.some((x) => x.id !== a.id && x.anchorId === a.anchorId)
  const tr = shared ? null : deleteAnchor(state, a.anchorId)
  if (tr) view.dispatch(tr)
  else documents.annotate(props.nodeId, (now) => now.filter((x) => x.id !== a.id), props.sourceId)
  show(null)
  backToText()
}

/** Shows the comment at an anchor of the text. */
async function goTo(anchorId: string): Promise<void> {
  layer.value = ''
  await nextTick()
  const a = all.value.find((x) => x.anchorId === anchorId && x.kind === 'comment' && !x.resolved)
  const item = [...(panel.value?.querySelectorAll<HTMLElement>('[data-annotation-id]') ?? [])].find((el) => el.dataset.annotationId === a?.id)
  item?.focus()
  item?.scrollIntoView?.({ block: 'nearest' })
}

defineExpose({ flush, write, goTo })

onBeforeUnmount(() => {
  props.editor.off('transaction', onTransaction)
  show(null)
})
</script>

<template>
  <aside
    ref="panel"
    class="luz-annotations"
    tabindex="-1"
    aria-label="Annotations"
    data-testid="luz-annotations"
  >
    <h2>Annotations</h2>
    <label
      v-if="layers.length > 1"
      class="luz-annotations__filter"
    >
      Show
      <select
        v-model="layer"
        data-testid="luz-annotations-layer"
      >
        <option value="">
          All
        </option>
        <option
          v-for="l in layers"
          :key="l"
          :value="l"
        >
          {{ nameOf(l) }}
        </option>
      </select>
    </label>

    <div
      v-if="draftAt !== null"
      class="luz-annotations__draft"
    >
      <strong>New comment</strong>
      <CommentForm
        ref="draft"
        text=""
        @save="add"
        @cancel="cancelDraft"
      />
      <p
        v-if="noText"
        class="luz-annotations__problem"
        role="alert"
      >
        This chapter has no text where the comment could go.
      </p>
    </div>

    <p
      v-if="shown.length === 0 && draftAt === null"
      class="luz-annotations__hint"
      data-testid="luz-annotations-empty"
    >
      No comments or suggestions in this chapter. To write a comment, use Comment in the toolbar.
    </p>
    <ul v-if="shown.length > 0">
      <li
        v-for="a in shown"
        :key="a.id"
        tabindex="-1"
        data-testid="luz-annotation"
        :data-annotation-id="a.id"
        :class="{ 'luz-annotations__resolved': a.resolved }"
        @mouseenter="show(a)"
        @mouseleave="show(null)"
        @focusin="show(a)"
        @focusout="show(null)"
      >
        <header>
          <strong>{{ isPending(a) ? 'Suggestion' : 'Comment' }}</strong>
          <span class="luz-annotations__hint">{{ nameOf(a.layer) }}{{ a.resolved ? ' · resolved' : '' }}</span>
          <button
            type="button"
            data-testid="luz-annotation-reveal"
            @click="reveal(a)"
          >
            Show in text
          </button>
        </header>
        <CommentForm
          v-if="editing === a.id"
          ref="forms"
          :text="a.body"
          @save="(body, done) => rewrite(a, body, done)"
          @cancel="(original) => rewrite(a, original, true)"
        />
        <p
          v-else-if="a.body"
          class="luz-annotations__body"
        >
          {{ a.body }}
        </p>
        <ProposalItem
          v-if="isPending(a)"
          :proposal="a"
          :busy="busy"
          :problem="problems.get(a.id)"
          @resolve="resolve(a, $event)"
        />
        <div
          v-if="isOwnComment(a) && editing !== a.id"
          class="luz-annotations__actions"
        >
          <button
            type="button"
            data-testid="luz-comment-edit"
            @click="startEdit(a)"
          >
            Edit
          </button>
          <button
            type="button"
            data-testid="luz-comment-resolve"
            @click="change(a, { resolved: !a.resolved })"
          >
            {{ a.resolved ? 'Reopen' : 'Resolve' }}
          </button>
          <button
            type="button"
            data-testid="luz-comment-delete"
            @click="remove(a, $event)"
          >
            Delete
          </button>
        </div>
      </li>
    </ul>
  </aside>
</template>

<style scoped>
.luz-annotations {
  flex: 0 0 280px;
  box-sizing: border-box;
  max-width: 50%;
  overflow: auto;
  padding: 12px;
  border-left: 1px solid var(--luz-border);
  background: var(--luz-bg-subtle);
  font-size: 13px;
}

.luz-annotations:focus,
.luz-annotations li:focus {
  outline: none;
}

.luz-annotations h2 {
  margin: 0 0 8px;
  font-size: 13px;
}

.luz-annotations__filter {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-bottom: 8px;
}

.luz-annotations__filter select {
  flex: 1 1 0;
  min-width: 0;
  height: 26px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-annotations ul {
  margin: 0;
  padding: 0;
  list-style: none;
}

.luz-annotations li,
.luz-annotations__draft {
  margin-bottom: 8px;
  padding: 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
}

.luz-annotations li:is(:hover, :focus-within) {
  border-color: var(--luz-focus-ring);
}

.luz-annotations header {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 2px 6px;
}

.luz-annotations header button {
  margin-left: auto;
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--luz-accent);
  font: inherit;
  cursor: pointer;
}

.luz-annotations__hint {
  margin: 0;
  color: var(--luz-fg-muted);
  overflow-wrap: anywhere;
}

.luz-annotations__body {
  margin: 4px 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.luz-annotations__problem {
  margin: 4px 0 0;
  color: var(--luz-danger);
}

.luz-annotations__actions {
  display: flex;
  gap: 6px;
  margin-top: 6px;
}

.luz-annotations__actions button {
  padding: 2px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
  cursor: pointer;
}

.luz-annotations__resolved .luz-annotations__body {
  color: var(--luz-fg-muted);
}
</style>
