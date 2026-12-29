<script setup lang="ts">
// The anchors of the project, by chapter, with a filter (LW-095).
import { computed, ref, useId } from 'vue'
import { useAnchorsStore, type AnchorSummary } from '../../stores/anchors'

export interface AnchorTarget {
  nodeId: string
  anchorId: string
}

const model = defineModel<AnchorTarget | null>({ required: true })

const anchors = useAnchorsStore()
const filter = ref('')
const name = useId()

/** Without case and accents: "capitulo" finds "Capítulo". */
const plain = (s: string): string => s.normalize('NFD').replace(/\p{M}/gu, '').toLowerCase()

interface Chapter {
  nodeId: string
  title: string
  anchors: AnchorSummary[]
}

const chapters = computed<Chapter[]>(() => {
  const words = plain(filter.value).split(/\s+/).filter(Boolean)
  const out = new Map<string, Chapter>()
  for (const a of anchors.list ?? []) {
    if (anchors.find(a.nodeId, a.anchorId) !== a) continue // the same id again in one chapter
    const all = plain(`${a.nodeTitle} ${a.anchorId} ${a.previewText}`)
    if (!words.every((w) => all.includes(w))) continue
    const chapter = out.get(a.nodeId) ?? { nodeId: a.nodeId, title: a.nodeTitle, anchors: [] }
    chapter.anchors.push(a)
    out.set(a.nodeId, chapter)
  }
  return [...out.values()]
})

const isChosen = (a: AnchorSummary): boolean => model.value?.nodeId === a.nodeId && model.value.anchorId === a.anchorId
</script>

<template>
  <div class="luz-anchors">
    <input
      v-model="filter"
      type="search"
      data-autofocus
      data-testid="luz-anchor-filter"
      aria-label="Filter the places"
      placeholder="Search by chapter, id or text"
      autocomplete="off"
      spellcheck="false"
    >
    <p
      v-if="anchors.error"
      class="luz-modal__problem"
      role="alert"
      data-testid="luz-anchor-error"
    >
      The list could not be read: {{ anchors.error.message }}
    </p>
    <p
      v-else-if="anchors.list === null"
      class="luz-modal__hint"
    >
      Loading…
    </p>
    <p
      v-else-if="chapters.length === 0"
      class="luz-modal__hint"
      data-testid="luz-anchor-none"
    >
      {{ anchors.list.length === 0
        ? 'There is no place to refer to yet. Click in a paragraph or heading, open Properties and give it an anchor id.'
        : 'Nothing found.' }}
    </p>
    <div
      v-else
      class="luz-anchors__list"
      role="radiogroup"
      aria-label="Places"
    >
      <fieldset
        v-for="c in chapters"
        :key="c.nodeId"
        data-testid="luz-anchor-chapter"
      >
        <legend>{{ c.title }}</legend>
        <label
          v-for="a in c.anchors"
          :key="a.anchorId"
          data-testid="luz-anchor"
        >
          <input
            type="radio"
            :name="name"
            :checked="isChosen(a)"
            @change="model = { nodeId: a.nodeId, anchorId: a.anchorId }"
          >
          <span class="luz-anchors__text">{{ a.previewText || '(no text)' }}</span>
          <code>{{ a.anchorId }}</code>
        </label>
      </fieldset>
    </div>
  </div>
</template>

<style scoped>
.luz-anchors {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-height: 0;
}

.luz-anchors__list {
  height: 260px;
  overflow: auto;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
}

.luz-anchors fieldset {
  min-width: 0;
  margin: 0;
  padding: 8px;
  border: 0;
}

.luz-anchors legend {
  padding: 0;
  font-weight: 600;
}

.luz-anchors label {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 3px 4px;
  border-radius: 4px;
  cursor: pointer;
}

.luz-anchors label:hover,
.luz-anchors label:has(input:checked) {
  background: var(--luz-bg-activity);
}

.luz-anchors__text {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.luz-anchors code {
  flex: none;
  max-width: 40%;
  overflow: hidden;
  color: var(--luz-fg-muted);
  text-overflow: ellipsis;
}
</style>
