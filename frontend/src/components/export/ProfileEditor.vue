<script setup lang="ts">
// Editor of one export profile (LW-100): name and slug, format, composition, output file name,
// batch flag, page geometry (TeX formats) and the preamble (LW-099 PreambleForm). Emits the
// edited profile through v-model; the store saves it.
import { computed, ref } from 'vue'
import PreambleForm from '../preamble/PreambleForm.vue'
import type { PreambleConfig, PreambleSource } from '../../stores/preamble'
import {
  TARGET_FORMATS,
  defaultOutputPattern,
  slugify,
  uniqueSlug,
  type ExportProfile,
  type PageGeometry,
} from '../../stores/exportProfiles'
import type { BuildComposition } from '../../types/manifest'

const props = defineProps<{
  modelValue: ExportProfile
  compositions: readonly BuildComposition[]
  problems: Record<string, string>
  takenSlugs: ReadonlySet<string>
  /** The slug saved in the project; undefined for a profile not saved yet. */
  savedSlug?: string | undefined
}>()
const emit = defineEmits<{ 'update:modelValue': [value: ExportProfile]; 'open-preamble': [] }>()

const p = computed(() => props.modelValue)
const usesTeX = computed(() => p.value.targetFormat !== 'epub')

function patch(next: Partial<ExportProfile>): void {
  emit('update:modelValue', { ...p.value, ...next })
}

/**
 * The slug follows the name only for a profile not saved yet, until the author edits the slug by
 * hand: renaming a saved profile keeps its slug, so its output file name does not change.
 */
const slugTouched = ref(false)
function onName(name: string): void {
  if (slugTouched.value || props.savedSlug !== undefined) patch({ name })
  else patch({ name, slug: uniqueSlug(slugify(name), props.takenSlugs) })
}
function onSlug(slug: string): void {
  slugTouched.value = true
  patch({ slug })
}

const modeOf = (id: string) => props.compositions.find((c) => c.id === id)?.mode

/** Default patterns are swapped with the format/composition; a hand-written one is kept. */
function isDefaultPattern(pattern: string): boolean {
  return TARGET_FORMATS.some((f) => [true, false].some((s) => defaultOutputPattern(f.value, s) === pattern))
}

function onFormat(targetFormat: string): void {
  const next: Partial<ExportProfile> = { targetFormat }
  if (isDefaultPattern(p.value.outputPattern)) next.outputPattern = defaultOutputPattern(targetFormat, modeOf(p.value.compositionId) === 'split_per_node')
  patch(next)
}

function onComposition(compositionId: string): void {
  const next: Partial<ExportProfile> = { compositionId }
  if (isDefaultPattern(p.value.outputPattern)) next.outputPattern = defaultOutputPattern(p.value.targetFormat, modeOf(compositionId) === 'split_per_node')
  patch(next)
}

function onGeometry(field: keyof PageGeometry, raw: string | boolean): void {
  const value = typeof raw === 'boolean' ? raw : raw.trim() === '' ? Number.NaN : Number(raw)
  patch({ pageGeometry: { ...p.value.pageGeometry, [field]: value } })
}

const preamble = computed<PreambleConfig>(() => ({
  engineId: p.value.engineId,
  preambleSource: (p.value.preambleSource || 'solver') as PreambleSource,
  customPreamblePath: p.value.customPreamblePath ?? '',
  preambleValues: p.value.preambleValues ?? {},
}))

function onPreamble(c: PreambleConfig): void {
  const next: ExportProfile = { ...p.value, engineId: c.engineId, preambleSource: c.preambleSource, preambleValues: c.preambleValues }
  if (c.customPreamblePath) next.customPreamblePath = c.customPreamblePath
  else delete next.customPreamblePath
  emit('update:modelValue', next)
}

const GEOMETRY: { field: keyof PageGeometry; label: string }[] = [
  { field: 'trimWidthMm', label: 'Page width' },
  { field: 'trimHeightMm', label: 'Page height' },
  { field: 'marginTopMm', label: 'Top margin' },
  { field: 'marginBottomMm', label: 'Bottom margin' },
  { field: 'marginInnerMm', label: 'Inner margin' },
  { field: 'marginOuterMm', label: 'Outer margin' },
  { field: 'bleedMm', label: 'Bleed' },
]
const num = (v: number) => (Number.isFinite(v) ? String(v) : '')
</script>

<template>
  <div
    class="luz-profile"
    data-testid="luz-profile-editor"
  >
    <section class="luz-profile__section">
      <div class="luz-profile__row">
        <label for="luz-profile-name">Name</label>
        <input
          id="luz-profile-name"
          type="text"
          data-testid="luz-profile-name"
          :value="p.name"
          @input="onName(($event.target as HTMLInputElement).value)"
        >
        <p
          v-if="problems.name"
          class="luz-profile__problem"
        >
          {{ problems.name }}
        </p>
      </div>
      <div class="luz-profile__row">
        <label for="luz-profile-slug">Short name</label>
        <input
          id="luz-profile-slug"
          type="text"
          data-testid="luz-profile-slug"
          :value="p.slug"
          @input="onSlug(($event.target as HTMLInputElement).value)"
        >
        <p
          v-if="problems.slug"
          class="luz-profile__problem"
          data-testid="luz-profile-slug-hint"
        >
          {{ problems.slug }}
        </p>
      </div>
      <div class="luz-profile__row">
        <label for="luz-profile-format">Format</label>
        <select
          id="luz-profile-format"
          data-testid="luz-profile-format"
          :value="p.targetFormat"
          @change="onFormat(($event.target as HTMLSelectElement).value)"
        >
          <option
            v-for="f in TARGET_FORMATS"
            :key="f.value"
            :value="f.value"
          >
            {{ f.label }}
          </option>
        </select>
      </div>
      <div class="luz-profile__row">
        <label for="luz-profile-composition">Contents</label>
        <select
          id="luz-profile-composition"
          data-testid="luz-profile-composition"
          :value="p.compositionId"
          @change="onComposition(($event.target as HTMLSelectElement).value)"
        >
          <option
            v-for="c in compositions"
            :key="c.id"
            :value="c.id"
          >
            {{ c.name }}
          </option>
        </select>
        <p
          v-if="problems.compositionId"
          class="luz-profile__problem"
        >
          {{ problems.compositionId }}
        </p>
      </div>
      <div class="luz-profile__row">
        <label for="luz-profile-pattern">Output file</label>
        <input
          id="luz-profile-pattern"
          type="text"
          data-testid="luz-profile-pattern"
          :value="p.outputPattern"
          @input="patch({ outputPattern: ($event.target as HTMLInputElement).value })"
        >
        <p class="luz-profile__note">
          Inside the project folder. Tokens: {projectSlug} {profileSlug} {nodeSlug} {date}
        </p>
        <p
          v-if="problems.outputPattern"
          class="luz-profile__problem"
          data-testid="luz-profile-pattern-hint"
        >
          {{ problems.outputPattern }}
        </p>
      </div>
      <label class="luz-profile__check">
        <input
          type="checkbox"
          data-testid="luz-profile-enabled"
          :checked="p.enabledInBatch"
          @change="patch({ enabledInBatch: ($event.target as HTMLInputElement).checked })"
        >
        Include in “Export all”
      </label>
      <p
        v-if="p.sourcePresetId"
        class="luz-profile__note"
        data-testid="luz-profile-preset-source"
      >
        Created from plugin preset {{ p.sourcePresetId }}; it is your own copy now.
      </p>
    </section>

    <section
      v-if="usesTeX"
      class="luz-profile__section"
      data-testid="luz-profile-geometry"
    >
      <h3>Page (mm)</h3>
      <div class="luz-profile__grid">
        <label
          v-for="g in GEOMETRY"
          :key="g.field"
        >
          <span>{{ g.label }}</span>
          <input
            type="number"
            step="0.5"
            :data-testid="`luz-profile-${g.field}`"
            :value="num(p.pageGeometry[g.field] as number)"
            @change="onGeometry(g.field, ($event.target as HTMLInputElement).value)"
          >
          <small
            v-if="problems[`pageGeometry.${g.field}`]"
            class="luz-profile__problem"
          >{{ problems[`pageGeometry.${g.field}`] }}</small>
        </label>
      </div>
      <label class="luz-profile__check">
        <input
          type="checkbox"
          data-testid="luz-profile-mirror"
          :checked="p.pageGeometry.mirrorMargins"
          @change="onGeometry('mirrorMargins', ($event.target as HTMLInputElement).checked)"
        >
        Mirror margins on facing pages
      </label>
    </section>

    <section
      v-if="usesTeX"
      class="luz-profile__section"
    >
      <h3>
        Typesetting
        <button
          type="button"
          class="luz-profile__link"
          data-testid="luz-profile-open-preamble"
          @click="emit('open-preamble')"
        >
          Open in its own tab
        </button>
      </h3>
      <PreambleForm
        :model-value="preamble"
        @update:model-value="onPreamble"
      />
      <p
        v-if="problems.customPreamblePath"
        class="luz-profile__problem"
      >
        {{ problems.customPreamblePath }}
      </p>
    </section>
  </div>
</template>

<style scoped>
.luz-profile {
  display: flex;
  flex-direction: column;
  gap: 16px;
  font-size: 13px;
}

.luz-profile__section {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.luz-profile h3 {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  font-size: 13px;
}

.luz-profile__row {
  display: grid;
  grid-template-columns: 110px 1fr;
  align-items: center;
  gap: 2px 8px;
}

.luz-profile__row > p {
  grid-column: 2;
}

.luz-profile input[type='text'],
.luz-profile input[type='number'],
.luz-profile select,
.luz-profile button {
  padding: 3px 8px;
  border: 1px solid var(--luz-border);
  border-radius: 4px;
  background: var(--luz-bg);
  color: var(--luz-fg);
}

.luz-profile__grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(130px, 1fr));
  gap: 8px;
}

.luz-profile__grid label {
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.luz-profile__note {
  margin: 0;
  color: var(--luz-fg-muted);
  font-size: 12px;
}

.luz-profile__problem {
  margin: 0;
  color: #e5534b;
  font-size: 12px;
}

.luz-profile__link {
  font-weight: normal;
  font-size: 12px;
}
</style>
