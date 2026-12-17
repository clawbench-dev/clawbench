<template>
  <!-- The market's single shell. Browse → detail → confirm are three levels of
       the same sheet; the source manager is a fourth. Desktop gets a source
       rail on the left, the phone a horizontal chip strip — the views and their
       data are identical, only the layout adapts. -->
  <div class="market-sheet-host">
  <BottomSheet
    :open="open"
    :title="sheetTitle"
    :size="wide ? 'wide' : 'narrow'"
    auto
    maximized
    panel-class="market-sheet"
    back-event="back"
    @close="closeSheet"
    @back="handleBack"
  >
    <div class="market-sheet__body" data-market-sheet>
      <!-- ── Browse ── -->
      <template v-if="view === 'browse'">
        <div v-if="!enabledSources.length" class="market-sheet__centered">
          <EmptyState :icon="Store" :title="t('settings.items.marketNoSourcesTitle')" :desc="noSourcesDesc" :fill="false">
            <template #action>
              <button type="button" class="fbtn fbtn-primary" data-market-sources-empty @click="view = 'sources'">
                {{ t('settings.items.marketAddSource') }}
              </button>
            </template>
          </EmptyState>
        </div>
        <template v-else>
          <!-- Desktop: a left rail of sources. -->
          <aside v-if="wide" class="market-rail" role="tablist">
            <button
              type="button"
              class="market-rail__item"
              :class="{ 'is-active': activeSource === 'all' }"
              data-source-tab="all"
              @click="selectSource('all')"
            >
              <Layers :size="13" />
              <span class="market-rail__name">{{ t('settings.items.marketAllSources') }}</span>
            </button>
            <button
              v-for="s in enabledSources"
              :key="s.id"
              type="button"
              class="market-rail__item"
              :class="{ 'is-active': activeSource === s.id }"
              :title="s.url"
              :data-source-tab="s.id"
              @click="selectSource(s.id)"
            >
              <Store :size="13" />
              <span class="market-rail__name">{{ s.name }}</span>
            </button>
            <button type="button" class="market-rail__item market-rail__manage" data-market-manage @click="view = 'sources'">
              <SlidersHorizontal :size="13" />
              <span class="market-rail__name">{{ t('settings.items.marketManageSources') }}</span>
            </button>
          </aside>

          <section class="market-main">
            <!-- Phone: the rail collapses into a scrollable chip strip. -->
            <div v-if="!wide" class="market-chips">
              <button
                type="button"
                class="market-chip"
                :class="{ 'is-active': activeSource === 'all' }"
                data-source-tab="all"
                @click="selectSource('all')"
              >
                {{ t('settings.items.marketAllSources') }}
              </button>
              <button
                v-for="s in enabledSources"
                :key="s.id"
                type="button"
                class="market-chip"
                :class="{ 'is-active': activeSource === s.id }"
                :data-source-tab="s.id"
                @click="selectSource(s.id)"
              >
                {{ s.name }}
              </button>
              <button type="button" class="market-chip market-chip--manage" data-market-manage @click="view = 'sources'">
                {{ t('settings.items.marketManageSources') }}
              </button>
            </div>

            <div class="market-toolbar">
              <div class="market-toolbar__search">
                <SearchInput v-model="query" :placeholder="searchPlaceholder" @enter="reload(true)" />
              </div>
              <span class="market-toolbar__count">{{ loading ? t('settings.items.marketLoading') : t('settings.items.marketResultCount', { count: items.length }) }}</span>
            </div>

            <div v-if="categories.length > 1" class="market-cats">
              <button
                v-for="c in categories"
                :key="c"
                type="button"
                class="market-chip market-chip--cat"
                :class="{ 'is-active': activeCategory === c }"
                :data-category="c"
                @click="activeCategory = c"
              >
                {{ c }}
              </button>
            </div>

            <div class="market-results">
              <div v-if="loading" class="market-skeletons" data-market-loading>
                <div v-for="n in 5" :key="n" class="market-skeleton" />
              </div>

              <div v-else-if="loadError" class="market-error" data-market-error>
                <CircleAlert :size="16" />
                <div class="market-error__body">
                  <div class="market-error__title">{{ t('settings.items.marketLoadFailed') }}</div>
                  <div class="market-error__text">{{ loadError }}</div>
                  <button type="button" class="fbtn market-error__retry" @click="reload(false)">
                    {{ t('settings.items.marketRetry') }}
                  </button>
                </div>
              </div>

              <EmptyState
                v-else-if="!items.length"
                :icon="query.trim() ? Search : Store"
                :title="query.trim() ? t('settings.items.marketNoMatch') : t('settings.items.marketSourceEmpty')"
                :desc="query.trim() ? t('settings.items.marketNoMatchHint') : t('settings.items.marketSourceEmptyHint')"
                :fill="false"
              />

              <template v-else>
                <MarketItemRow
                  v-for="it in filteredItems"
                  :key="it.source_id + '/' + it.id"
                  :item="it"
                  :installed="isInstalled(it)"
                  :source-name="activeSource === 'all' ? sourceName(it.source_id) : ''"
                  :update="updateFor(it)"
                  @open="openDetail(it)"
                  @install="confirmInstall(it)"
                />
                <div v-if="nextCursor" class="market-more">
                  <button type="button" class="fbtn" :disabled="loadingMore" @click="loadMore">
                    {{ loadingMore ? t('settings.items.marketLoading') : t('settings.items.marketLoadMore') }}
                  </button>
                </div>
              </template>
            </div>
          </section>
        </template>
      </template>

      <!-- ── Detail ── -->
      <template v-else-if="view === 'detail' || view === 'confirm'">
        <div class="market-detail">
          <div class="market-detail__scroll">
            <div class="market-detail__inner">
              <div v-if="detailLoading" class="market-skeletons" data-detail-loading>
                <div v-for="n in 4" :key="n" class="market-skeleton" />
              </div>
              <div v-else-if="detailError" class="market-error" data-detail-error>
                <CircleAlert :size="16" />
                <div class="market-error__body">
                  <div class="market-error__title">{{ t('settings.items.marketDetailFailed') }}</div>
                  <div class="market-error__text">{{ detailError }}</div>
                  <button type="button" class="fbtn market-error__retry" @click="loadDetail">
                    {{ t('settings.items.marketRetry') }}
                  </button>
                </div>
              </div>

              <template v-else-if="detail">
                <div class="market-detail__head">
                  <div class="market-detail__icon">{{ detailInitial }}</div>
                  <div class="market-detail__titlebox">
                    <div class="market-detail__name">
                      {{ detail.name }}
                      <span v-if="detail.version" class="market-detail__ver">v{{ detail.version }}</span>
                      <span v-if="detail.verified" class="market-badge market-badge--ok">
                        <ShieldCheck :size="11" />
                        {{ t('settings.items.marketVerified') }}
                      </span>
                    </div>
                    <div class="market-detail__sub">
                      <span v-if="detail.publisher">{{ detail.publisher }}</span>
                      <span>· {{ sourceName(detail.source_id) }}</span>
                      <span v-if="detail.license">· {{ detail.license }}</span>
                    </div>
                  </div>
                </div>
                <p class="market-detail__desc">{{ detail.description }}</p>

                <!-- What installing actually does, per kind. This is the trust
                     block: it is the only place the user sees the command, the
                     target directory, or the requested capabilities. -->
                <section v-if="kind === 'mcp' && detail.mcp" class="market-section">
                  <div class="market-section__label">
                    {{ detail.mcp.transport === 'stdio' ? t('settings.items.marketMcpWillRun') : t('settings.items.marketMcpConnects') }}
                  </div>
                  <div class="market-code">{{ mcpCommand }}</div>
                  <div class="market-section__hint">
                    {{ detail.mcp.transport === 'stdio' ? t('settings.items.marketMcpStdioHint') : t('settings.items.marketMcpRemoteHint') }}
                  </div>
                  <div class="market-section__label">{{ t('settings.items.marketMcpTools', { count: detail.mcp.tools }) }}</div>
                  <div class="market-chiplist">
                    <span v-for="n in detail.mcp.tool_names.slice(0, 24)" :key="n" class="market-tag">{{ n }}</span>
                    <span v-if="detail.mcp.tools > detail.mcp.tool_names.length" class="market-tag">
                      +{{ detail.mcp.tools - detail.mcp.tool_names.length }}
                    </span>
                  </div>
                </section>

                <section v-if="kind === 'skills' && detail.skill" class="market-section">
                  <div class="market-section__label">{{ t('settings.items.marketSkillInstallsTo') }}</div>
                  <div class="market-code">{{ detail.skill.install_dir }}</div>
                  <div class="market-section__hint">
                    {{ detail.skill.files > 0
                      ? t('settings.items.marketSkillHint', { count: detail.skill.files })
                      : t('settings.items.marketSkillHintNoCount') }}
                  </div>
                  <div v-if="detail.skill.preview" class="market-section__label">SKILL.md</div>
                  <pre v-if="detail.skill.preview" class="market-code market-code--pre">{{ detail.skill.preview }}</pre>
                </section>

                <section v-if="kind === 'apps' && detail.app" class="market-section">
                  <div class="market-section__label">{{ t('settings.items.marketAppCapabilities') }}</div>
                  <div class="market-chiplist">
                    <span
                      v-for="c in appCapabilities"
                      :key="c"
                      class="market-tag"
                      :class="{ 'market-tag--warn': isRiskyCapability(c) }"
                    >{{ capabilityLabel(c) }}</span>
                    <span v-if="!appCapabilities.length" class="market-tag">{{ t('settings.items.marketNoCapabilities') }}</span>
                  </div>
                  <div class="market-section__hint">{{ t('settings.items.marketAppCapabilityHint') }}</div>
                  <div class="market-kv">
                    <span>{{ t('settings.items.marketAppAdds') }}</span>
                    <span>{{ t('settings.items.marketAppAddsValue', { agents: detail.app.agents, mcp: detail.app.mcp, skills: detail.app.skills }) }}</span>
                  </div>
                  <div class="market-kv">
                    <span>{{ t('settings.items.marketAppSize') }}</span>
                    <span>{{ formatBytes(detail.app.size) }}</span>
                  </div>
                  <div class="market-kv">
                    <span>{{ t('settings.items.marketAppIntegrity') }}</span>
                    <span>{{ t('settings.items.marketAppIntegrityValue') }}</span>
                  </div>
                </section>

                <!-- ── Confirm (same scroll area; the footer switches) ── -->
                <section v-if="view === 'confirm'" class="market-confirm">
                  <div class="market-confirm__title">{{ t('settings.items.marketConfirmTitle', { name: detail.name }) }}</div>
                  <div class="market-confirm__sub">{{ confirmSub }}</div>
                  <ul class="market-confirm__list">
                    <li v-for="(row, i) in confirmRows" :key="i">
                      <CircleCheck :size="13" />
                      <span><b>{{ row[0] }}{{ t('settings.items.marketConfirmLabelSep') }}</b>{{ row[1] }}</span>
                    </li>
                  </ul>

                  <!-- The name is the ACP server name: renaming an MCP server
                       rebuilds the agents' tool cache, so a clash is never
                       overwritten silently. -->
                  <div v-if="nameEditable" class="market-section">
                    <div class="market-section__label">{{ t('settings.items.marketMcpName') }}</div>
                    <input v-model="installName" class="market-input" data-install-name />
                    <div v-if="conflict" class="market-conflict" data-name-conflict>
                      <span>{{ t('settings.items.marketNameConflict', { name: conflict }) }}</span>
                      <label class="market-conflict__opt">
                        <input v-model="replaceExisting" type="checkbox" data-install-replace />
                        {{ t('settings.items.marketReplace') }}
                      </label>
                    </div>
                  </div>

                  <div v-if="envFields.length" class="market-section">
                    <div class="market-section__label">{{ t('settings.items.marketNeedsSecrets') }}</div>
                    <label v-for="f in envFields" :key="(f.kind ?? 'env') + '/' + f.name" class="market-field">
                      <span class="market-field__label">
                        {{ f.name }}
                        <span v-if="f.required" class="market-field__req">*</span>
                      </span>
                      <input
                        v-model="envValues[f.name]"
                        class="market-input"
                        :type="f.secret ? 'password' : 'text'"
                        :placeholder="f.description || (f.secret ? t('settings.items.marketPasteSecret') : '')"
                        autocomplete="off"
                        :data-env="f.name"
                      />
                    </label>
                  </div>

                  <div class="market-confirm__warn">{{ confirmWarn }}</div>
                  <div v-if="installError" class="market-confirm__error" data-install-error>
                    {{ installError }}
                    <button
                      v-if="suggestedName"
                      type="button"
                      class="fbtn market-confirm__use-name"
                      data-use-suggested-name
                      @click="useSuggestedName"
                    >{{ t('settings.items.marketUseName', { name: suggestedName }) }}</button>
                  </div>
                </section>
              </template>
            </div>
          </div>

          <!-- Footer: full-width action on the phone, right-aligned on desktop. -->
          <div class="market-detail__footer">
            <template v-if="view === 'detail'">
              <button type="button" class="fbtn" @click="backToBrowse">{{ t('settings.items.marketBack') }}</button>
              <button
                type="button"
                class="fbtn fbtn-primary market-detail__primary"
                :disabled="!detail || detailLoading || alreadyInstalled"
                data-detail-install
                @click="confirmInstallDetail"
              >
                {{ alreadyInstalled ? t('settings.items.marketInstalled') : t('settings.items.marketInstall') }}
              </button>
            </template>
            <template v-else>
              <button type="button" class="fbtn" :disabled="installing" @click="view = 'detail'">
                {{ t('settings.items.marketCancel') }}
              </button>
              <button
                type="button"
                class="fbtn fbtn-primary market-detail__primary"
                :disabled="installing || !canInstall"
                data-confirm-install
                @click="doInstall"
              >
                <component :is="installing ? LoaderCircle : Download" :size="14" :class="{ 'market-spin': installing }" />
                {{ installing ? t('settings.items.marketInstalling') : t('settings.items.marketConfirmInstall') }}
              </button>
            </template>
          </div>
        </div>
      </template>

      <!-- ── Source manager ── -->
      <template v-else-if="view === 'sources'">
        <div class="market-detail">
          <div class="market-detail__scroll">
            <div class="market-detail__inner market-sources">
              <div v-if="sourcesError" class="market-confirm__error" data-sources-error>{{ sourcesError }}</div>

              <div class="market-src-list">
                <div v-for="s in sources" :key="s.id" class="market-src-row" :data-source-row="s.id">
                  <div class="market-src-row__main">
                    <div class="market-src-row__name">
                      <template v-if="editingId === s.id">
                        <input v-model="editName" class="market-input market-src-row__input" data-source-edit-name />
                      </template>
                      <template v-else>
                        {{ s.name }}
                        <span class="market-tag" :class="s.builtin ? 'market-tag--builtin' : 'market-tag--custom'">
                          {{ s.builtin ? t('settings.items.marketSourceBuiltin') : t('settings.items.marketSourceCustom') }}
                        </span>
                      </template>
                    </div>
                    <template v-if="editingId === s.id">
                      <input v-model="editUrl" class="market-input market-src-row__input" data-source-edit-url />
                      <input
                        v-model="editToken"
                        class="market-input market-src-row__input"
                        type="password"
                        :placeholder="s.has_token ? t('settings.items.marketTokenKeep') : t('settings.items.marketTokenPlaceholder')"
                        autocomplete="off"
                        data-source-edit-token
                      />
                    </template>
                    <div v-else class="market-src-row__url">{{ s.url }}</div>
                  </div>
                  <div class="market-src-row__actions">
                    <template v-if="editingId === s.id">
                      <button type="button" class="fbtn fbtn-primary" :disabled="sourcesBusy" @click="saveEdit(s)">
                        {{ t('settings.items.marketSave') }}
                      </button>
                      <button type="button" class="fbtn" :disabled="sourcesBusy" @click="editingId = ''">
                        {{ t('settings.items.marketCancel') }}
                      </button>
                    </template>
                    <template v-else>
                      <!-- A switch implies "reversible". For a built-in it flips
                           a disabled-list entry; a custom source has no such
                           field server-side (PATCH enabled:false DELETES it), so
                           only built-ins get it — deleting is the explicit
                           trash button below. -->
                      <label
                        v-if="s.builtin"
                        class="market-switch"
                        :title="s.enabled ? t('settings.items.marketDisable') : t('settings.items.marketEnable')"
                      >
                        <input
                          type="checkbox"
                          :checked="s.enabled"
                          :disabled="sourcesBusy"
                          :data-source-toggle="s.id"
                          @change="toggleSource(s, ($event.target as HTMLInputElement).checked)"
                        />
                        <span class="market-switch__track" />
                      </label>
                      <!-- Built-ins reject name/url/token edits, so their pencil
                           would only ever fail. -->
                      <button
                        v-if="!s.builtin"
                        type="button"
                        class="market-icon-btn"
                        :title="t('settings.items.marketEditSource')"
                        :aria-label="t('settings.items.marketEditSource')"
                        :data-source-edit="s.id"
                        @click="startEdit(s)"
                      >
                        <Pencil :size="13" />
                      </button>
                      <!-- Built-ins can be disabled but never deleted. -->
                      <button
                        v-if="!s.builtin"
                        type="button"
                        class="market-icon-btn market-icon-btn--danger"
                        :title="t('settings.items.marketDeleteSource')"
                        :aria-label="t('settings.items.marketDeleteSource')"
                        :data-source-delete="s.id"
                        @click="removeSource(s)"
                      >
                        <Trash2 :size="13" />
                      </button>
                    </template>
                  </div>
                </div>
              </div>

              <div class="market-section__hint">{{ t('settings.items.marketSourceRule') }}</div>

              <div class="market-add-source">
                <div class="market-section__label">{{ t('settings.items.marketAddSourceTitle') }}</div>
                <input
                  v-model="newName"
                  class="market-input"
                  :placeholder="t('settings.items.marketSourceNamePlaceholder')"
                  data-new-source-name
                />
                <select v-model="newType" class="market-input market-input--select" data-new-source-type>
                  <option v-for="tp in sourceTypes" :key="tp.value" :value="tp.value">{{ tp.label }}</option>
                </select>
                <input
                  v-model="newUrl"
                  class="market-input"
                  :placeholder="urlPlaceholder"
                  data-new-source-url
                />
                <input
                  v-model="newToken"
                  class="market-input"
                  type="password"
                  :placeholder="t('settings.items.marketTokenPlaceholder')"
                  autocomplete="off"
                  data-new-source-token
                />
                <button
                  type="button"
                  class="fbtn fbtn-primary market-add-source__submit"
                  :disabled="!canAddSource || sourcesBusy"
                  data-add-source
                  @click="addSource"
                >
                  {{ t('settings.items.marketAdd') }}
                </button>
                <div class="market-section__hint">{{ protocolHint }}</div>
              </div>
            </div>
          </div>
          <div class="market-detail__footer">
            <button type="button" class="fbtn" data-sources-back @click="leaveSources">
              {{ t('settings.items.marketBack') }}
            </button>
          </div>
        </div>
      </template>
    </div>
  </BottomSheet>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  CircleAlert,
  CircleCheck,
  Download,
  Layers,
  LoaderCircle,
  Pencil,
  Search,
  ShieldCheck,
  SlidersHorizontal,
  Store,
  Trash2,
} from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import MarketItemRow from '@/components/market/MarketItemRow.vue'
import '@/assets/modal-footer-btn.css'
import { getWideScreenState } from '@/composables/useWideScreenLayout'
import { useToast } from '@/composables/useToast'
import {
  addMarketSource,
  deleteMarketSource,
  fetchMarketItem,
  fetchMarketItems,
  installMarketItem,
  isMarketTimeout,
  marketErrorMessage,
  updateMarketSource,
  useMarkets,
  type MarketEnvField,
  type MarketItem,
  type MarketItemDetail,
  type MarketKind,
  type MarketSource,
  type MarketUpdate,
} from '@/composables/useMarkets'
import { appLog } from '@/utils/appLog'

type View = 'browse' | 'detail' | 'confirm' | 'sources'

const props = defineProps<{
  open: boolean
  kind: MarketKind
  /** Installed names/ids from the page; compared case-insensitively. */
  installedNames: string[]
  /** Entries the page knows have a newer version (from 检查更新). */
  updates: MarketUpdate[]
  /** Opening straight on one source (the page's source chips). */
  initialSource?: string
  /** Opening straight on the source manager ("管理市场源" / "添加"). */
  startView?: 'browse' | 'sources'
  /** Preview-only: force the narrow layout regardless of the real viewport. */
  _force?: string
}>()

const emit = defineEmits<{
  (e: 'close'): void
  /** After a successful install; the page reloads its own list. */
  (e: 'installed', result: { name: string; replaced: boolean; version: string }): void
  /** The source list changed (add/edit/enable/delete). */
  (e: 'sources-changed'): void
}>()

const { t } = useI18n()
const { isWideScreen } = getWideScreenState()
const toast = useToast()
const { sources, enabledSources, load: loadSources } = useMarkets(props.kind)

const view = ref<View>('browse')
const wide = computed(() => (props._force === 'phone' ? false : isWideScreen.value))

// ── Browse ──
const activeSource = ref('all')
const query = ref('')
const activeCategory = ref('')
const items = ref<MarketItem[]>([])
const nextCursor = ref('')
const loading = ref(false)
const loadingMore = ref(false)
const loadError = ref('')
let browseSeq = 0
/** Typing filters after a pause; Enter still fires immediately. */
let queryTimer: ReturnType<typeof setTimeout> | undefined
watch(query, () => {
  if (!props.open || view.value !== 'browse') return
  clearTimeout(queryTimer)
  queryTimer = setTimeout(() => void reload(true), 300)
})
onBeforeUnmount(() => clearTimeout(queryTimer))

const installedSet = computed(() => new Set(props.installedNames.map((n) => n.trim().toLowerCase())))

const categories = computed(() => {
  const out: string[] = []
  const seen = new Set<string>()
  for (const it of items.value) {
    for (const c of it.categories ?? []) {
      if (!seen.has(c)) {
        seen.add(c)
        out.push(c)
      }
    }
  }
  return out
})

const filteredItems = computed(() => {
  const c = activeCategory.value
  if (!c) return items.value
  return items.value.filter((it) => (it.categories ?? []).includes(c))
})

const searchPlaceholder = computed(() =>
  props.kind === 'mcp'
    ? t('settings.items.marketSearchMcp')
    : props.kind === 'skills'
      ? t('settings.items.marketSearchSkills')
      : t('settings.items.marketSearchApps'),
)

const noSourcesDesc = computed(() =>
  props.kind === 'apps'
    ? t('settings.items.marketNoSourcesAppsDesc')
    : t('settings.items.marketNoSourcesDesc'),
)

const sheetTitle = computed(() => {
  if (view.value === 'sources') return t('settings.items.marketSources')
  if (view.value === 'detail' || view.value === 'confirm') return t('settings.items.marketDetailTitle')
  return props.kind === 'mcp'
    ? t('settings.items.marketMcpTitle')
    : props.kind === 'skills'
      ? t('settings.items.marketSkillsTitle')
      : t('settings.items.marketAppsTitle')
})

function sourceName(id: string): string {
  return sources.value.find((s) => s.id === id)?.name ?? id
}

function isInstalled(it: Pick<MarketItem, 'name' | 'id' | 'install_name'>): boolean {
  // The display name may be a pretty title ("Brave Search") while the installed
  // entry is the sanitized one ("brave-search"); `install_name` is the same key
  // the server will use, so it decides first.
  const installedKey = (it.install_name ?? '').trim().toLowerCase()
  if (installedKey && installedSet.value.has(installedKey)) return true
  const name = (it.name ?? '').trim().toLowerCase()
  if (name && installedSet.value.has(name)) return true
  const id = (it.id ?? '').trim().toLowerCase()
  return !!id && installedSet.value.has(id)
}

function updateFor(it: MarketItem): MarketUpdate | null {
  const u = props.updates.find((x) =>
    x.kind === props.kind
    && (x.source_id === it.source_id && x.item_id === it.id
      || x.local_key.toLowerCase() === it.name.toLowerCase()),
  )
  return u ?? null
}

function selectSource(id: string) {
  if (activeSource.value === id) return
  activeSource.value = id
  activeCategory.value = ''
  void reload(false)
}

async function reload(force: boolean) {
  if (!props.open) return
  const seq = ++browseSeq
  loadError.value = ''
  loading.value = true
  // A selection whose source was just disabled falls back to "all" rather
  // than showing an empty list the user cannot explain.
  if (activeSource.value !== 'all' && !enabledSources.value.some((s) => s.id === activeSource.value)) {
    activeSource.value = 'all'
  }
  try {
    const data = await fetchMarketItems(props.kind, activeSource.value, query.value)
    if (seq !== browseSeq) return
    items.value = data.items ?? []
    nextCursor.value = data.next_cursor ?? ''
  } catch (err) {
    if (seq !== browseSeq) return
    items.value = []
    nextCursor.value = ''
    loadError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'browse failed', err)
  } finally {
    if (seq === browseSeq) loading.value = false
  }
  // force is kept for the retry button; the request itself always refetches.
  void force
}

async function loadMore() {
  if (!nextCursor.value || loadingMore.value) return
  const seq = browseSeq
  loadingMore.value = true
  try {
    const data = await fetchMarketItems(props.kind, activeSource.value, query.value, nextCursor.value)
    if (seq !== browseSeq) return
    items.value = [...items.value, ...(data.items ?? [])]
    nextCursor.value = data.next_cursor ?? ''
  } catch (err) {
    appLog.w('MarketSheet', 'load more failed', err)
  } finally {
    loadingMore.value = false
  }
}

// ── Detail / confirm ──
const detail = ref<MarketItemDetail | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
const installName = ref('')
const replaceExisting = ref(false)
const envValues = reactive<Record<string, string>>({})
const installing = ref(false)
const installError = ref('')
/** A colliding name the server proposed, offered as one click. */
const suggestedName = ref('')

const detailInitial = computed(() =>
  (detail.value?.icon || detail.value?.name || '?').slice(0, 1).toUpperCase(),
)

/** An index entry may omit capabilities; the wire value is then null. */
const appCapabilities = computed(() => detail.value?.app?.capabilities ?? [])

const mcpCommand = computed(() => {
  const m = detail.value?.mcp
  if (!m) return ''
  if (m.transport === 'stdio') return [m.command, ...(m.args ?? [])].join(' ')
  return m.transport ? `${m.transport.toUpperCase()} ${m.url}` : m.url
})

const envFields = computed<MarketEnvField[]>(() => {
  const d = detail.value
  if (!d) return []
  if (props.kind === 'mcp' && d.mcp) {
    return [
      ...(d.mcp.env ?? []).map((f) => ({ ...f, kind: 'env' as const })),
      ...(d.mcp.headers ?? []).map((f) => ({ ...f, kind: 'header' as const })),
    ]
  }
  return []
})

/** MCP names are user-editable because the name is the ACP server name. */
const nameEditable = computed(() => props.kind === 'mcp' && !!detail.value?.mcp)

const alreadyInstalled = computed(() => {
  if (!detail.value) return false
  // An MCP server can be installed under a different name, so for MCP the
  // confirm view's own name field decides (clash → conflict, not "installed").
  if (nameEditable.value) return false
  return isInstalled(detail.value)
})

const conflict = computed(() => {
  if (!nameEditable.value || replaceExisting.value) return ''
  const n = installName.value.trim().toLowerCase()
  if (!n) return ''
  return installedSet.value.has(n) ? installName.value.trim() : ''
})

const canInstall = computed(() => {
  if (!detail.value) return false
  if (conflict.value) return false
  for (const f of envFields.value) {
    if (f.required && !(envValues[f.name] ?? '').trim()) return false
  }
  return true
})

const confirmSub = computed(() => {
  const what = props.kind === 'mcp'
    ? t('settings.items.marketConfirmSubMcp')
    : props.kind === 'skills'
      ? t('settings.items.marketConfirmSubSkill')
      : t('settings.items.marketConfirmSubApp')
  return what
})

const confirmRows = computed<[string, string][]>(() => {
  const d = detail.value
  if (!d) return []
  if (props.kind === 'mcp' && d.mcp) {
    const rows: [string, string][] = [
      [
        d.mcp.transport === 'stdio' ? t('settings.items.marketConfirmRun') : t('settings.items.marketConfirmConnect'),
        d.mcp.transport === 'stdio' ? mcpCommand.value : d.mcp.url,
      ],
      [
        t('settings.items.marketConfirmSecrets'),
        envFields.value.length
          ? t('settings.items.marketConfirmSecretsCount', { count: envFields.value.length })
          : t('settings.items.marketConfirmNoSecrets'),
      ],
      [t('settings.items.marketConfirmScope'), t('settings.items.marketScopeAllAgents')],
    ]
    return rows
  }
  if (props.kind === 'skills' && d.skill) {
    return [
      [t('settings.items.marketConfirmDir'), d.skill.install_dir],
      [
        t('settings.items.marketConfirmContent'),
        d.skill.files > 0
          ? t('settings.items.marketConfirmContentValue', { count: d.skill.files })
          : t('settings.items.marketConfirmContentUnknown'),
      ],
      [t('settings.items.marketConfirmScope'), t('settings.items.marketScopeAllAgents')],
    ]
  }
  if (props.kind === 'apps' && d.app) {
    return [
      [t('settings.items.marketConfirmDownload'), d.homepage || `${sourceName(d.source_id)} · ${d.name}`],
      [t('settings.items.marketConfirmCheck'), t('settings.items.marketConfirmCheckValue')],
      [t('settings.items.marketConfirmCaps'), capabilityList(d.app.capabilities ?? [])],
    ]
  }
  return []
})

const confirmWarn = computed(() =>
  props.kind === 'mcp'
    ? t('settings.items.marketWarnMcp')
    : props.kind === 'skills'
      ? t('settings.items.marketWarnSkill')
      : t('settings.items.marketWarnApp'),
)

async function openDetail(it: MarketItem) {
  // The list row carries everything the header needs; per-kind fields arrive
  // with the detail call a moment later.
  detail.value = { ...it, homepage: '', license: '' }
  detailLoading.value = true
  detailError.value = ''
  installError.value = ''
  envValuesClear()
  replaceExisting.value = false
  view.value = 'detail'
  try {
    const d = await fetchMarketItem(props.kind, it.source_id, it.id)
    // The user may have gone back while this was in flight.
    if (view.value !== 'detail' && view.value !== 'confirm') return
    detail.value = d
    installName.value = seedInstallName(d)
    for (const f of [...(d.mcp?.env ?? []), ...(d.mcp?.headers ?? [])]) {
      if (f.default) envValues[f.name] = f.default
    }
  } catch (err) {
    if (view.value !== 'detail' && view.value !== 'confirm') return
    detailError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'detail failed', err)
  } finally {
    detailLoading.value = false
  }
}

/** The name an MCP server is installed under, in order of trust. */
function seedInstallName(d: MarketItemDetail): string {
  return d.mcp?.suggested_name || d.install_name || d.name
}

function envValuesClear() {
  for (const k of Object.keys(envValues)) delete envValues[k]
}

function loadDetail() {
  if (detail.value) void openDetail(detail.value)
}

function confirmInstall(it: MarketItem) {
  void openDetail(it).then(() => {
    if (!detailError.value && view.value === 'detail') view.value = 'confirm'
  })
}

function confirmInstallDetail() {
  if (alreadyInstalled.value) return
  // The name field must already hold the suggestion when the clash check runs;
  // it is seeded after the detail request, so a late-arriving value is adopted
  // here rather than compared against an empty string.
  if (nameEditable.value && !installName.value && detail.value) installName.value = seedInstallName(detail.value)
  view.value = 'confirm'
}

function backToBrowse() {
  view.value = 'browse'
  detail.value = null
}

function collectEnv(): { env: Record<string, string>; headers: Record<string, string> } {
  const env: Record<string, string> = {}
  const headers: Record<string, string> = {}
  for (const f of envFields.value) {
    const v = (envValues[f.name] ?? '').trim()
    if (!v) continue
    if (f.kind === 'header') headers[f.name] = v
    else env[f.name] = v
  }
  return { env, headers }
}

function useSuggestedName() {
  if (!suggestedName.value) return
  installName.value = suggestedName.value
  suggestedName.value = ''
  installError.value = ''
}

async function doInstall() {
  const d = detail.value
  if (!d || installing.value || !canInstall.value) return
  installing.value = true
  installError.value = ''
  const { env, headers } = collectEnv()
  try {
    const result = await installMarketItem(props.kind, {
      source_id: d.source_id,
      id: d.id,
      env,
      headers,
      name: nameEditable.value ? installName.value.trim() : undefined,
      replace: replaceExisting.value,
    })
    toast.show(
      result.replaced
        ? t('settings.items.marketInstalledReplaced', { name: result.name })
        : t('settings.items.marketInstalledToast', { name: result.name }),
      { icon: 'success', type: 'success' },
    )
    emit('installed', { name: result.name, replaced: result.replaced, version: result.version })
    detail.value = null
    view.value = 'browse'
    void reload(false)
  } catch (err) {
    // Shown verbatim: the server names the failing step (source unreachable,
    // runner missing, checksum). A name clash also carries `suggested_name`,
    // which is offered as the fix instead of leaving the user to invent one.
    const suggested = (err as { detail?: { suggested_name?: string } } | null)?.detail?.suggested_name
    if (suggested && nameEditable.value) {
      installError.value = t('settings.items.marketNameTakenSuggestion', {
        message: marketErrorMessage(err, String(err)),
        name: suggested,
      })
      suggestedName.value = suggested
    } else if (isMarketTimeout(err)) {
      installError.value = t('settings.items.marketInstallTimeout')
    } else {
      installError.value = marketErrorMessage(err, String(err))
    }
    appLog.w('MarketSheet', 'install failed', err)
  } finally {
    installing.value = false
  }
}

// ── Source manager ──
const sourcesType: Record<MarketKind, { value: string; labelKey: string }[]> = {
  mcp: [{ value: 'mcp-registry', labelKey: 'settings.items.marketTypeMcpRegistry' }],
  // skills-sh is the built-in source only; AddSource rejects it by hand, so
  // offering it here would be a guaranteed error.
  skills: [
    { value: 'claude-marketplace', labelKey: 'settings.items.marketTypeClaudeMarketplace' },
    { value: 'clawbench-skill-index', labelKey: 'settings.items.marketTypeSkillIndex' },
  ],
  apps: [{ value: 'clawbench-app-index', labelKey: 'settings.items.marketTypeAppIndex' }],
}
const sourceTypes = computed(() => sourcesType[props.kind].map((tp) => ({ value: tp.value, label: t(tp.labelKey) })))

const newName = ref('')
const newType = ref('')
const newUrl = ref('')
const newToken = ref('')
const sourcesBusy = ref(false)
const sourcesError = ref('')
const editingId = ref('')
const editName = ref('')
const editUrl = ref('')
const editToken = ref('')

const urlPlaceholder = computed(() => {
  if (props.kind === 'apps') return 'https://apps.example.com/index.json'
  if (props.kind === 'skills') {
    return newType.value === 'clawbench-skill-index'
      ? 'https://skills.example.com/index.json'
      : 'https://git.example.com/team/skills.git'
  }
  return 'https://mcp.example.com'
})

const protocolHint = computed(() =>
  newType.value === 'mcp-registry'
    ? t('settings.items.marketHintMcpRegistry')
    : newType.value === 'claude-marketplace'
      ? t('settings.items.marketHintClaudeMarketplace')
      : newType.value === 'clawbench-skill-index'
        ? t('settings.items.marketHintSkillIndex')
        : t('settings.items.marketHintAppIndex'),
)

const canAddSource = computed(() =>
  newName.value.trim() !== '' && newUrl.value.trim() !== '' && newType.value !== '',
)

function startEdit(s: MarketSource) {
  editingId.value = s.id
  editName.value = s.name
  editUrl.value = s.url
  editToken.value = ''
}

async function afterSourceMutation() {
  await loadSources(true)
  emit('sources-changed')
}

async function addSource() {
  if (!canAddSource.value || sourcesBusy.value) return
  sourcesBusy.value = true
  sourcesError.value = ''
  try {
    await addMarketSource(props.kind, {
      name: newName.value.trim(),
      type: newType.value,
      url: newUrl.value.trim(),
      token: newToken.value,
    })
    newName.value = ''
    newUrl.value = ''
    newToken.value = ''
    await afterSourceMutation()
    toast.show(t('settings.items.marketSourceAdded'), { icon: 'success', type: 'success' })
  } catch (err) {
    sourcesError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'add source failed', err)
  } finally {
    sourcesBusy.value = false
  }
}

async function saveEdit(s: MarketSource) {
  if (sourcesBusy.value) return
  sourcesBusy.value = true
  sourcesError.value = ''
  try {
    const body: { name?: string; url?: string; token?: string } = {}
    if (editName.value.trim() && editName.value.trim() !== s.name) body.name = editName.value.trim()
    if (!s.builtin && editUrl.value.trim() && editUrl.value.trim() !== s.url) body.url = editUrl.value.trim()
    // Empty means "keep the stored token" — same convention as git source tokens.
    if (editToken.value) body.token = editToken.value
    if (Object.keys(body).length) await updateMarketSource(props.kind, s.id, body)
    editingId.value = ''
    await afterSourceMutation()
  } catch (err) {
    sourcesError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'save source failed', err)
  } finally {
    sourcesBusy.value = false
  }
}

async function toggleSource(s: MarketSource, enabled: boolean) {
  sourcesBusy.value = true
  sourcesError.value = ''
  try {
    await updateMarketSource(props.kind, s.id, { enabled })
    await afterSourceMutation()
    if (view.value === 'browse') void reload(false)
  } catch (err) {
    sourcesError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'toggle source failed', err)
    // Re-read so the switch snaps back instead of claiming a state the server
    // rejected.
    await afterSourceMutation()
  } finally {
    sourcesBusy.value = false
  }
}

async function removeSource(s: MarketSource) {
  if (s.builtin || sourcesBusy.value) return
  sourcesBusy.value = true
  sourcesError.value = ''
  try {
    await deleteMarketSource(props.kind, s.id)
    await afterSourceMutation()
  } catch (err) {
    sourcesError.value = marketErrorMessage(err, String(err))
    appLog.w('MarketSheet', 'delete source failed', err)
  } finally {
    sourcesBusy.value = false
  }
}

// ── helpers ──
function isRiskyCapability(c: string): boolean {
  return /write|exec|script|run|delete|remove/i.test(c)
}

function capabilityLabel(c: string): string {
  const key = `settings.items.marketCap_${c.replace(/[^a-zA-Z0-9]/g, '_')}`
  const text = t(key)
  return text === key ? c : `${c} · ${text}`
}

function capabilityList(caps: string[]): string {
  if (!caps.length) return t('settings.items.marketNoCapabilities')
  return caps.map(capabilityLabel).join(t('common.listSeparator'))
}

function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '—'
  if (n >= 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MB`
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KB`
  return `${n} B`
}

function closeSheet() {
  emit('close')
}

/** Escape inside a field only leaves the field; outside it steps back a view.
 *  The listener lives on document because BottomSheet teleports its panel to
 *  <body> — a handler on this host would never see the key. Capture phase and
 *  stopPropagation keep the shell's own Esc handler from closing the whole
 *  sheet at the same time. */
function onDocumentEscape(e: KeyboardEvent) {
  if (!props.open || e.key !== 'Escape') return
  const el = e.target as HTMLElement | null
  const tag = el?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el?.isContentEditable) return
  // Another dialog on top owns the key; so does a sheet above this one.
  if (document.querySelector('.dlg-overlay, .modal-overlay')) return
  const overlays = document.querySelectorAll('.bs-overlay')
  const mine = document.querySelector('[data-market-sheet]')?.closest('.bs-overlay')
  if (mine && overlays[overlays.length - 1] !== mine) return
  e.stopPropagation()
  handleBack()
}

onMounted(() => document.addEventListener('keydown', onDocumentEscape, true))
onBeforeUnmount(() => document.removeEventListener('keydown', onDocumentEscape, true))

/** Back from the source manager: show the (possibly changed) browse list. */
function leaveSources() {
  view.value = 'browse'
  void reload(false)
}

// Back at a second-level view returns to browse; only the first level closes
// the sheet (the edge-swipe goes through back-event).
function handleBack() {
  if (view.value === 'browse') {
    closeSheet()
    return
  }
  if (view.value === 'sources') {
    leaveSources()
    return
  }
  backToBrowse()
}

// Each opening starts from browse; the shell stays mounted between openings.
watch(() => props.open, (open) => {
  if (!open) return
  const toSources = props.startView === 'sources'
  view.value = toSources ? 'sources' : 'browse'
  detail.value = null
  installError.value = ''
  loadError.value = ''
  activeCategory.value = ''
  query.value = ''
  newType.value = sourceTypes.value[0]?.value ?? ''
  void loadSources(true).then(() => {
    activeSource.value = props.initialSource && enabledSources.value.some((s) => s.id === props.initialSource)
      ? props.initialSource
      : 'all'
    // Browsing is not needed behind the source manager; it starts when the
    // user goes back to the list.
    if (!toSources) void reload(false)
  })
}, { immediate: true })
</script>

<style scoped>
/* The sheet body has no padding of its own; each view owns its inset. */
.market-sheet__body {
  display: flex;
  flex: 1;
  /* Both floors matter on a phone: without min-height the list cannot scroll,
     and without min-width a long command in a row stretches the sheet past the
     viewport instead of breaking. */
  min-height: 0;
  min-width: 0;
  height: 100%;
}
.market-sheet__centered {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-7);
}

/* ── Browse ── */
.market-rail {
  flex: 0 0 calc(200 * var(--dp));
  display: flex;
  flex-direction: column;
  gap: calc(2 * var(--dp));
  padding: var(--space-4);
  border-right: 1px solid var(--border-color);
  overflow-y: auto;
}
.market-rail__item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
  text-align: left;
  cursor: pointer;
}
.market-rail__item:hover {
  background: var(--bg-tertiary);
}
.market-rail__item.is-active {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color);
}
.market-rail__name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.market-rail__manage {
  margin-top: auto;
  color: var(--text-muted);
}

.market-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}
/* The phone chip strip scrolls sideways, so it needs its own clipping: the
   sheet's surface is behind it, and a chip cut at the edge must read as
   "more to the right", not as text painted over the neighbouring row. */
.market-chips {
  display: flex;
  gap: var(--space-2);
  overflow-x: auto;
  scrollbar-width: none;
  /* Bleed to the panel edge so the cut chip is cut by the panel, not by the
     list's own padding. */
  margin: 0 calc(-1 * var(--space-5));
  padding: var(--space-3) var(--space-5) 0;
  background: var(--bg-secondary);
}
.market-chips::-webkit-scrollbar {
  display: none;
}
.market-chip {
  flex: none;
  height: calc(26 * var(--dp));
  padding: 0 calc(10 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: nowrap;
  cursor: pointer;
}
.market-chip.is-active {
  border-color: var(--accent-color);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}
.market-chip--manage {
  border-style: dashed;
  color: var(--text-muted);
}
.market-toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-5) var(--space-2);
}
.market-toolbar__search {
  flex: 1;
  min-width: 0;
}
.market-toolbar__count {
  flex: none;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
}
.market-cats {
  display: flex;
  gap: var(--space-2);
  overflow-x: auto;
  scrollbar-width: none;
  margin: 0 calc(-1 * var(--space-5));
  padding: 0 var(--space-5) var(--space-2);
  background: var(--bg-secondary);
}
.market-cats::-webkit-scrollbar {
  display: none;
}
.market-results {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 0 var(--space-3) var(--space-4);
}
.market-skeletons {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-3);
}
.market-skeleton {
  height: calc(52 * var(--dp));
  border-radius: var(--radius-sm);
  background: linear-gradient(90deg, var(--bg-tertiary) 25%, var(--bg-secondary) 50%, var(--bg-tertiary) 75%);
  background-size: 200% 100%;
  animation: market-shimmer 1.4s ease infinite;
}
@keyframes market-shimmer {
  to {
    background-position: -200% 0;
  }
}
@media (prefers-reduced-motion: reduce) {
  .market-skeleton {
    animation: none;
  }
}
.market-more {
  display: flex;
  justify-content: center;
  padding: var(--space-3);
}
.market-error {
  display: flex;
  gap: var(--space-3);
  padding: var(--space-5);
  color: var(--color-red);
}
.market-error__body {
  min-width: 0;
}
.market-error__title {
  font-weight: var(--font-weight-medium);
}
.market-error__text {
  margin-top: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
}
.market-error__retry {
  margin-top: var(--space-3);
}

/* ── Detail ── */
.market-detail {
  flex: 1;
  min-width: 0;
  min-height: 0;
  display: flex;
  flex-direction: column;
}
.market-detail__scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}
.market-detail__inner {
  padding: var(--space-5) var(--space-7);
  max-width: calc(760 * var(--dp));
  margin: 0 auto;
}
.market-detail__head {
  display: flex;
  gap: var(--space-4);
  align-items: flex-start;
}
.market-detail__icon {
  flex: none;
  width: calc(44 * var(--dp));
  height: calc(44 * var(--dp));
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}
.market-detail__titlebox {
  min-width: 0;
}
.market-detail__name {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-3);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}
.market-detail__ver {
  font-size: var(--font-size-sm);
  font-weight: normal;
  color: var(--text-muted);
}
.market-detail__sub {
  margin-top: var(--space-1);
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}
.market-detail__desc {
  margin: var(--space-4) 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}
.market-badge {
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  font-size: var(--font-size-2xs);
  font-weight: normal;
  padding: 0 var(--space-2);
  border-radius: var(--radius-full);
  border: 1px solid var(--border-color);
  color: var(--text-muted);
}
.market-badge--ok {
  color: var(--color-green);
  border-color: color-mix(in srgb, var(--color-green) 35%, transparent);
}
.market-section {
  margin-top: var(--space-5);
}
.market-section__label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: calc(0.5 * var(--dp));
  margin-bottom: var(--space-2);
}
.market-section__hint {
  margin-top: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
.market-code {
  padding: var(--space-2) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-tertiary);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  overflow-x: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.market-code--pre {
  margin: 0;
  max-height: calc(240 * var(--dp));
  overflow-y: auto;
}
.market-chiplist {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}
.market-tag {
  font-size: var(--font-size-xs);
  padding: 1px var(--space-3);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
}
.market-tag--warn {
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 10%, transparent);
}
.market-tag--builtin {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
}
.market-tag--custom {
  color: var(--text-muted);
}
.market-kv {
  display: flex;
  justify-content: space-between;
  gap: var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  padding: var(--space-2) 0;
}

/* ── Confirm ── */
.market-confirm {
  margin-top: var(--space-6);
  padding-top: var(--space-5);
  border-top: 1px solid var(--border-color);
}
.market-confirm__title {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
}
.market-confirm__sub {
  margin-top: var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}
.market-confirm__list {
  list-style: none;
  margin: var(--space-4) 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}
.market-confirm__list li {
  display: flex;
  gap: var(--space-3);
  align-items: flex-start;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow-wrap: anywhere;
}
.market-confirm__warn {
  margin-top: var(--space-4);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  border: 1px solid color-mix(in srgb, var(--color-yellow) 35%, transparent);
  background: color-mix(in srgb, var(--color-yellow) 8%, transparent);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.market-confirm__use-name {
  display: block;
  margin-top: var(--space-2);
}
.market-confirm__error {
  margin-top: var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--color-red);
  overflow-wrap: anywhere;
}
.market-field {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin-top: var(--space-3);
}
.market-field__label {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}
.market-field__req {
  color: var(--color-red);
}
.market-input {
  box-sizing: border-box;
  width: 100%;
  height: calc(24 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-md);
}
.market-input:focus {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
.market-input--select {
  padding: 0 var(--space-2);
}
.market-conflict {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--color-yellow);
}
.market-conflict__opt {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--text-secondary);
}
.market-detail__footer {
  flex: none;
  display: flex;
  justify-content: flex-end;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-6);
  border-top: 1px solid var(--border-color);
}

/* ── Sources ── */
.market-sources {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}
.market-src-list {
  display: flex;
  flex-direction: column;
}
.market-src-row {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3) 0;
  border-bottom: 1px solid var(--border-color);
}
.market-src-row__main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}
.market-src-row__name {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--space-2);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}
.market-src-row__url {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow-wrap: anywhere;
}
.market-src-row__input {
  height: calc(28 * var(--dp));
}
.market-src-row__actions {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--space-3);
}
.market-icon-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  padding: 0;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text-secondary);
  cursor: pointer;
}
.market-icon-btn:hover:not(:disabled) {
  background: var(--bg-tertiary);
}
.market-icon-btn--danger:hover {
  color: var(--color-red);
  border-color: color-mix(in srgb, var(--color-red) 40%, transparent);
}
.market-icon-btn:disabled {
  opacity: var(--opacity-disabled);
  cursor: default;
}
.market-switch {
  display: inline-flex;
  align-items: center;
  cursor: pointer;
}
.market-switch input {
  position: absolute;
  opacity: 0;
  width: 0;
  height: 0;
}
.market-switch__track {
  position: relative;
  width: calc(34 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  transition: background var(--duration-base);
}
.market-switch__track::after {
  content: '';
  position: absolute;
  top: calc(2 * var(--dp));
  left: calc(2 * var(--dp));
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  border-radius: 50%;
  background: var(--bg-primary);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.25);
  transition: transform var(--duration-base);
}
.market-switch input:checked + .market-switch__track {
  background: var(--accent-color);
  border-color: var(--accent-color);
}
.market-switch input:checked + .market-switch__track::after {
  transform: translateX(calc(14 * var(--dp)));
}
.market-switch input:focus-visible + .market-switch__track {
  box-shadow: 0 0 0 calc(2 * var(--dp)) var(--focus-ring);
}
.market-add-source {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  margin-top: var(--space-3);
  padding-top: var(--space-4);
  border-top: 1px solid var(--border-color);
}
.market-add-source__submit {
  align-self: flex-start;
}
.market-spin {
  animation: market-spin 1s linear infinite;
}
@keyframes market-spin {
  to {
    transform: rotate(360deg);
  }
}
@media (prefers-reduced-motion: reduce) {
  .market-spin {
    animation-duration: 3s;
  }
}

/* ── Phone: bottom drawer ── */
@media (max-width: 640px) {
  /* The phone chip strip scrolls horizontally, so a chip cut at the right edge
     must read as "more to scroll", not as an overlapped label: pin a background
     on the sheet surface underneath and keep the chips above it. */
  .market-chips,
  .market-cats {
    position: relative;
    z-index: 1;
  }
  .market-detail__inner {
    padding: var(--space-4) var(--space-5);
  }
  .market-toolbar {
    padding: var(--space-3) var(--space-4) var(--space-2);
  }
  .market-results {
    padding: 0 var(--space-2) var(--space-3);
  }
  /* The install action is the whole footer: one full-width button. */
  .market-detail__footer {
    padding: var(--space-3) var(--space-4);
  }
  .market-detail__primary {
    flex: 1;
  }
  .market-detail__footer:has(.market-detail__primary) .fbtn:not(.market-detail__primary) {
    flex: none;
  }
}
</style>
