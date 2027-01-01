<script setup lang="ts">
// Finds plugins in the marketplace and installs them (LW-102).
import { ref } from 'vue'
import { usePluginsStore, type CatalogEntry } from '../../stores/plugins'
import { problemText } from './problems'

const emit = defineEmits<{ installed: [id: string] }>()
const store = usePluginsStore()
const query = ref('')

const PRICING: Readonly<Record<string, string>> = { free: 'Free', paid: 'Paid', freemium: 'Free, with paid features' }

async function install(e: CatalogEntry): Promise<void> {
  await store.installFromMarketplace(e)
  emit('installed', e.id)
}

function action(e: CatalogEntry): string {
  const p = store.byId(e.id)
  if (!p) return 'Install'
  return p.version === e.latestVersion ? 'Installed' : 'Update'
}
</script>

<template>
  <section>
    <h3>Marketplace</h3>
    <form
      role="search"
      class="luz-market__search"
      @submit.prevent="store.search(query)"
    >
      <input
        v-model="query"
        type="search"
        aria-label="Find plugins"
        placeholder="Find plugins"
        data-testid="luz-market-query"
      >
      <button
        type="submit"
        data-testid="luz-market-search"
      >
        Search
      </button>
    </form>
    <p
      v-if="store.searchError"
      class="luz-modal__problem"
      role="alert"
      data-testid="luz-market-problem"
    >
      {{ problemText(store.searchError) }}
    </p>
    <p
      v-else-if="store.found?.length === 0"
      class="luz-modal__hint"
      role="status"
      data-testid="luz-market-none"
    >
      No plugin was found.
    </p>
    <ul
      v-if="store.found?.length"
      class="luz-plugins__list"
    >
      <li
        v-for="e in store.found"
        :key="e.id"
        :data-testid="`luz-market-${e.id}`"
      >
        <div class="luz-plugins__about">
          <strong>{{ e.name }}</strong> {{ e.latestVersion }}
          <div class="luz-modal__hint">
            {{ e.publisher }} · {{ PRICING[e.pricingModel] ?? e.pricingModel }}
          </div>
          <div>{{ e.description }}</div>
        </div>
        <button
          type="button"
          :aria-label="`${action(e)} ${e.name}`"
          :disabled="store.busy || action(e) === 'Installed'"
          @click="install(e)"
        >
          {{ action(e) }}
        </button>
      </li>
    </ul>
    <p
      v-if="store.searching"
      class="luz-modal__hint"
      role="status"
    >
      Searching…
    </p>
    <button
      v-else-if="store.more"
      type="button"
      data-testid="luz-market-more"
      @click="store.searchMore()"
    >
      Show more
    </button>
  </section>
</template>

<style scoped>
.luz-market__search {
  flex-direction: row !important;
  gap: 8px !important;
  margin-bottom: 8px;
}
</style>
