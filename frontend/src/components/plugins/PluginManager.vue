<script setup lang="ts">
// The plugins dialog (LW-102): the installed plugins, a package from a file, and the marketplace. The
// question about permissions or a license takes the place of all that, so Escape leaves the question
// first and the dialog then.
import { computed, nextTick, onMounted, ref, useTemplateRef } from 'vue'
import { usePluginsStore, type InstalledPlugin } from '../../stores/plugins'
import ModalBox from '../editor/ModalBox.vue'
import LicensePrompt from './LicensePrompt.vue'
import MarketplaceSearch from './MarketplaceSearch.vue'
import PermissionApprovalDialog from './PermissionApprovalDialog.vue'
import { focusLost } from './focus'
import { problemText } from './problems'

const emit = defineEmits<{ close: [] }>()
const store = usePluginsStore()
const root = useTemplateRef<HTMLElement>('root')

/** The plugin whose removal is to be confirmed. */
const removing = ref<string | null>(null)

const title = computed(() => {
  if (!store.asked) return 'Plugins'
  return store.question?.kind === 'license' ? 'License' : 'Permissions'
})

const problem = computed(() => (store.error ? problemText(store.error) : ''))

/** The list may have replaced the control that had the focus. */
async function focusPlugin(id?: string): Promise<void> {
  await nextTick()
  if (!focusLost()) return
  const el = id && root.value?.querySelector<HTMLElement>(`[data-plugin="${id}"] button`)
  ;(el || root.value?.querySelector<HTMLElement>('[data-testid="luz-plugins-install"]'))?.focus()
}

async function toggle(p: InstalledPlugin): Promise<void> {
  removing.value = null
  await (p.enabled ? store.disable(p.id) : store.enable(p.id))
  if (!store.question) await focusPlugin(p.id)
}

async function answer(f: () => Promise<void> | void): Promise<void> {
  const id = store.question?.pluginId
  await f()
  if (id && !store.question) await focusPlugin(id)
}

async function remove(p: InstalledPlugin): Promise<void> {
  if (removing.value !== p.id) {
    removing.value = p.id
    return
  }
  removing.value = null
  await store.uninstall(p.id)
  await focusPlugin(p.id)
}

async function installFile(): Promise<void> {
  await store.installFile()
  await focusPlugin()
}

function onClose(): void {
  if (store.question) void answer(store.cancel)
  else emit('close')
}

onMounted(() => {
  store.reset()
  void store.load()
})
</script>

<template>
  <ModalBox
    :title="title"
    wide
    @close="onClose"
  >
    <div
      ref="root"
      class="luz-plugins"
      data-testid="luz-plugins"
    >
      <template v-if="store.question && store.asked">
        <LicensePrompt
          v-if="store.question.kind === 'license'"
          :name="store.asked.name"
          :problem="problem"
          :busy="store.busy"
          @activate="(token) => answer(() => store.activate(token))"
          @cancel="answer(store.cancel)"
        />
        <!-- The key asks anew when the permissions changed meanwhile. -->
        <PermissionApprovalDialog
          v-else
          :key="store.question.permissions.join()"
          :name="store.asked.name"
          :publisher="store.asked.publisher"
          :permissions="store.question.permissions"
          :busy="store.busy"
          @approve="answer(store.approve)"
          @cancel="answer(store.cancel)"
        />
      </template>
      <template v-else>
        <p
          v-if="problem"
          class="luz-modal__problem"
          role="alert"
          data-testid="luz-plugins-problem"
        >
          {{ problem }}
        </p>
        <p
          class="luz-modal__hint"
          role="status"
          data-testid="luz-plugins-notice"
        >
          {{ store.notice }}
        </p>

        <section>
          <h3>Installed</h3>
          <p
            v-if="store.installed?.length === 0"
            class="luz-modal__hint"
            data-testid="luz-plugins-none"
          >
            No plugin is installed.
          </p>
          <ul class="luz-plugins__list">
            <li
              v-for="p in store.installed ?? []"
              :key="p.id"
              :data-plugin="p.id"
              :data-testid="`luz-plugin-${p.id}`"
            >
              <div class="luz-plugins__about">
                <strong>{{ p.name }}</strong> {{ p.version }}
                <div class="luz-modal__hint">
                  {{ p.publisher }} · {{ p.enabled ? 'On' : 'Off' }}
                </div>
                <div v-if="removing === p.id">
                  Remove this plugin? What it stored in your projects stays there.
                </div>
              </div>
              <button
                type="button"
                :aria-label="`Turn ${p.enabled ? 'off' : 'on'} ${p.name}`"
                :disabled="store.busy"
                data-action="toggle"
                @click="toggle(p)"
              >
                {{ p.enabled ? 'Turn off' : 'Turn on' }}
              </button>
              <button
                v-if="removing === p.id"
                type="button"
                data-action="keep"
                @click="removing = null; focusPlugin(p.id)"
              >
                Keep
              </button>
              <button
                type="button"
                :aria-label="`${removing === p.id ? 'Confirm: remove' : 'Remove'} ${p.name}`"
                :disabled="store.busy"
                data-action="remove"
                @click="remove(p)"
              >
                {{ removing === p.id ? 'Yes, remove' : 'Remove…' }}
              </button>
            </li>
          </ul>
          <button
            type="button"
            data-autofocus
            data-testid="luz-plugins-install"
            :disabled="store.busy"
            @click="installFile"
          >
            Install from a file…
          </button>
        </section>

        <MarketplaceSearch @installed="focusPlugin" />

        <div class="luz-modal__buttons">
          <button
            type="button"
            data-testid="luz-plugins-close"
            @click="emit('close')"
          >
            Close
          </button>
        </div>
      </template>
    </div>
  </ModalBox>
</template>

<style scoped>
.luz-plugins,
.luz-plugins :deep(section) {
  min-width: 0;
}

.luz-plugins :deep(h3) {
  margin: 12px 0 8px;
  font-size: 14px;
}

.luz-plugins :deep(.luz-plugins__list) {
  margin: 0 0 8px;
  padding: 0;
  list-style: none;
}

.luz-plugins :deep(.luz-plugins__list li) {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 0;
  border-bottom: 1px solid var(--luz-border);
}

.luz-plugins :deep(.luz-plugins__about) {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
}

.luz-plugins :deep(.luz-plugins__list button) {
  flex: none;
}
</style>
