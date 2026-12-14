<template>
  <div
    v-if="showBreadcrumb"
    ref="barRef"
    class="dir-breadcrumb"
    data-horizontal-scroll="true"
    @wheel="onHorizontalWheel"
  >
    <!-- Filesystem root, shown ONLY while browsing project-external. The Home
         crumb below always means "project root", so an external browse needs a
         separate way back up to "/" — otherwise the only exit from /var/log
         would be the project root and the filesystem could not be walked. -->
    <template v-if="showRootCrumb">
      <span
        class="crumb crumb-fs-root"
        :class="{ current: isAtFsRoot }"
        :draggable="isWideScreen"
        :title="fsRootTitle"
        @dragstart="onCrumbDragStart(fsRootPath, 'FSRoot', $event)"
        @dragend="cleanupDragGhost()"
        @click="!isAtFsRoot && $emit('navigate', fsRootPath)"
      >
        <HardDrive :size="14" />
      </span>
      <span class="crumb-sep">/</span>
    </template>
    <span
      class="crumb crumb-home"
      :draggable="isWideScreen"
      :title="homeTitle"
      @dragstart="onCrumbDragStart(homeDragPath, 'Home', $event)"
      @dragend="cleanupDragGhost()"
      @click="!isAtProjectRoot && $emit('navigate', homePath)"
      :class="{ external: isExternalBrowse, current: isAtProjectRoot }"
    >
      <Home :size="14" />
    </span>
    <template v-for="(part, i) in parts" :key="i">
      <span class="crumb-sep">/</span>
      <span
        class="crumb"
        :class="{ current: i === parts.length - 1 }"
        :draggable="isWideScreen"
        @dragstart="onCrumbDragStart(crumbPath(parts.slice(0, i + 1)), part, $event)"
        @dragend="cleanupDragGhost()"
        @click="i < parts.length - 1 && $emit('navigate', crumbPath(parts.slice(0, i + 1)))"
      >{{ part }}</span>
    </template>
    <!-- Separator before the copy button. Hidden at the project root, where
         there are no segments — a dangling "/" would read as a missing crumb. -->
    <span v-if="!isAtProjectRoot" class="crumb-sep" />
    <CopyButton :text="fullPath" :size="13" title-key="jump.copyPath" class="crumb-copy-btn" @click.stop />
  </div>
</template>

<script setup>
import { computed, ref, watch, onMounted, nextTick } from 'vue'
import { Home, HardDrive } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { splitPath, normalizeSlashes, isAbsolutePath, uncShareRoot } from '@/utils/path.ts'
import { store } from '@/stores/app.ts'
import { startAttachDrag, cleanupDragGhost } from '@/utils/attachDrag.ts'
import CopyButton from '@/components/common/CopyButton.vue'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout.ts'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'

const props = defineProps({
  path: { type: String, default: '' },
  /**
   * Whether "" means the PROJECT root (the file manager) or the filesystem's
   * top level (ProjectDialog's picker, which has no project concept). Decides
   * what the Home crumb targets and whether a filesystem-root crumb is needed.
   */
  projectScoped: { type: Boolean, default: true },
})
defineEmits(['navigate'])
const { t } = useI18n()
const { isWideScreen } = useWideScreenLayout()

const barRef = ref(null)

/**
 * 把视口推到最右，让当前目录（路径末尾）落在画面里。
 *
 * 长路径下这条 strip 会横向溢出，而滚动条是故意藏起来的（见下方 CSS），
 * 视口又默认停在最左；于是尾部——恰好是「我现在在哪」——被裁在框外，
 * 加上没有任何提示，用户会以为路径被截断了。每次 path 变化后自动跟到
 * 末尾，就总能看见当前目录。内容没超出时目标算作 0，不会乱滚。
 */
function scrollToEnd() {
  const el = barRef.value
  if (!el) return
  el.scrollLeft = Math.max(0, el.scrollWidth - el.clientWidth)
}

// 默认 pre 时机：回调早于渲染，先等一个 tick 让新 crumb 落进 DOM 再量宽。
watch(() => props.path, async () => {
  await nextTick()
  scrollToEnd()
})

// 打开弹框时路径可能已经很深，挂载后同样贴到末尾。
onMounted(() => {
  nextTick(scrollToEnd)
})

/** Browsing a directory outside the project (only meaningful when scoped). */
const isExternalBrowse = computed(() => props.projectScoped && isAbsolutePath(props.path))

/**
 * Filesystem root of the browsed absolute path: "/" on POSIX, "C:/" on Windows,
 * and the share root ("//nas/media") for a UNC path — a share is its own top,
 * just like a drive, because the network neighbourhood above it is not
 * listable.
 */
const fsRootPath = computed(() => {
  const norm = normalizeSlashes(props.path)
  const unc = uncShareRoot(norm)
  if (unc) return unc
  const drive = norm.match(/^([A-Za-z]:)\//)
  return drive ? `${drive[1]}/` : '/'
})

/**
 * The Home crumb ALWAYS means "project root" ("" — the backend resolves it),
 * never the browsed directory's own root. That gives the user one predictable
 * exit no matter how deep an external tree they wandered into.
 */
const homePath = computed(() => '')

/**
 * An external browse also needs a crumb for the FILESYSTEM root, because Home
 * has been repurposed as "project root" — without it there would be no way back
 * up to "/" (Back alone walks up and eventually strands the user there).
 */
const showRootCrumb = computed(() => isExternalBrowse.value)

/** Tooltips make the two adjacent roots unambiguous in an external browse. */
const homeTitle = computed(() => (isExternalBrowse.value ? t('file.nav.backToProject') : t('file.nav.projectRoot')))
const fsRootTitle = computed(() => t('file.nav.fsRoot'))

function onCrumbDragStart(path, name, e) {
  if (!isWideScreen.value) return
  // A directory crumb can be dropped on the chat (attach) or on another folder
  // in the manager (move), so it is the one attach source that advertises move.
  startAttachDrag(e, path, { name: name || '/', isDir: true, effectAllowed: 'move' })
}

/**
 * Absolute path for the current breadcrumb.
 *
 * `props.path` is either project-relative (FileManager) or already absolute
 * (ProjectDialog browsing arbitrary dirs). Only combine with the project root
 * for relative paths; copy absolute paths as-is (separators normalized).
 */
const fullPath = computed(() => {
  const value = props.path
  // At the project root `path` is "" (the backend resolves that), so the only
  // meaningful copy target is the project root directory itself — that is what
  // the Home crumb stands for. An empty string would make CopyButton a no-op
  // (it never writes an empty clipboard), leaving the button visibly dead.
  if (!value) {
    if (!props.projectScoped) return ''
    // Strip a trailing separator so the copied value matches how paths are
    // written elsewhere (a bare "/" root keeps its single slash).
    const root = normalizeSlashes(store.state.projectRoot || '')
    return root.length > 1 ? root.replace(/\/+$/, '') : root
  }
  const normValue = normalizeSlashes(value)
  const root = normalizeSlashes(store.state.projectRoot || '')
  return isAbsolutePath(value)
    ? normValue
    : root ? root.replace(/\/+$/, '') + '/' + normValue.replace(/^\/+/, '') : normValue.replace(/^\/+/, '')
})

// Reconstruct a path from breadcrumb segments,
// using the appropriate separator for the platform.
function reconstructPath(segments) {
  if (segments.length === 0) return ''
  // Windows: first segment like "C:\" already includes the root separator
  if (/^[A-Za-z]:\\$/.test(segments[0])) {
    return segments[0] + segments.slice(1).join('\\')
  }
  // UNC: the first segment is the whole share root ("//nas/media"), which
  // already carries its own leading separators.
  if (segments[0].startsWith('//')) {
    return segments.join('/')
  }
  // Join with "/" (relative path, no leading slash)
  return segments.join('/')
}

const parts = computed(() => {
  if (!props.path || props.path === '.') return []
  const segments = splitPath(props.path).filter(p => p !== '')
  // On Windows, merge bare drive letter "C:" into "C:\"
  // so it displays as a single root crumb, not a broken segment
  if (segments.length > 0 && /^[A-Za-z]:$/.test(segments[0])) {
    segments[0] = segments[0] + '\\'
  }
  // A UNC share ("//nas/media/docs") is one root crumb plus the rest, exactly
  // like "C:\" — otherwise it renders as "nas / media / docs" and clicking
  // "media" would navigate to the POSIX path "/nas/media".
  const unc = uncShareRoot(props.path)
  if (unc) {
    const rest = normalizeSlashes(props.path).slice(unc.length).replace(/^\/+|\/+$/g, '')
    return [unc, ...(rest ? rest.split('/') : [])]
  }
  return segments
})

/**
 * Sitting at the project root itself: nothing below the Home crumb, and the
 * path is project-relative (an absolute path is an external browse). Home is
 * then the current location — it must not offer a self-navigation.
 *
 * Requires a KNOWN project root: with no project loaded there is nothing to
 * point at, and the copy button would copy an empty string.
 */
const isAtProjectRoot = computed(
  () =>
    props.projectScoped &&
    parts.value.length === 0 &&
    !isExternalBrowse.value &&
    !!store.state.projectRoot,
)

/**
 * Whether to render at all. `parts` is empty both for "nothing to show"
 * (the picker at its top level) and for the POSIX filesystem root, where
 * `splitPath('/')` yields no segments. Hiding the bar in the latter case traps
 * the user: the up-one-level button is a no-op there (`dirName('/')` is `'/'`)
 * and the Home crumb is the only way back to the project. Windows never hit
 * this — `C:\` keeps a `C:` segment, so the bar stayed visible.
 *
 * The file manager ALSO keeps the bar at the project root: the Home crumb is
 * then the current location, and the path-copy button is the one place to grab
 * the absolute project root. The directory picker (no project concept) still
 * hides at its top level — there `parts` empty genuinely means "nothing".
 */
const showBreadcrumb = computed(
  () => parts.value.length > 0 || isExternalBrowse.value || isAtProjectRoot.value,
)

/** Browsing the filesystem root itself — there is nothing above it. */
const isAtFsRoot = computed(() => isExternalBrowse.value && fsRootPath.value === normalizeSlashes(props.path))

/**
 * Reconstruct a path from breadcrumb segments, preserving the FORM of the
 * input path. `props.path` is either project-relative (the file manager inside
 * the project) or absolute (ProjectDialog's directory picker, and the file
 * manager browsing a project-external directory) — a crumb must stay in
 * whichever form the input used, or the jump resolves against the wrong root.
 *
 * Both consumers accept either form: ProjectDialog's onBreadcrumbNavigate
 * re-normalizes both, and the file manager passes the value straight to
 * navigateToDir (which routes absolute paths through /api/projects).
 */
function crumbPath(segments) {
  if (segments.length === 0) return ''
  const joined = reconstructPath(segments)
  // Windows: reconstructPath already restored the "C:\" root, so `joined` is
  // absolute as-is (prepending "/" would produce "/C:\Users").
  if (/^[A-Za-z]:[\\/]/.test(joined)) return joined
  // UNC: same reasoning — the share root already carries its "//server/share".
  if (joined.startsWith('//')) return joined
  return isAbsolutePath(props.path) ? '/' + joined.replace(/^\/+/, '') : joined
}

/**
 * Path carried by the Home crumb's drag payload. The click target is "" (the
 * project root, a backend-resolved notion), but the attach flow reads a real
 * filesystem path — so it gets the project root directory itself.
 */
const homeDragPath = computed(() => normalizeSlashes(store.state.projectRoot || '') || '/')
</script>

<style scoped>
.dir-breadcrumb {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  overflow-x: auto;
  font-size: var(--font-size-md);
  color: var(--text-muted, #999);
  scrollbar-width: none;
}
.dir-breadcrumb::-webkit-scrollbar {
  display: none;
}

.crumb {
  padding: calc(3 * var(--dp)) var(--space-3);
  border-radius: var(--radius-xs);
  cursor: pointer;
  white-space: nowrap;
  transition: background var(--duration-base);
  display: inline-flex;
  align-items: center;
}

@media (hover: hover) {
  .crumb:hover {
    background: var(--bg-secondary, #e0e0e0);
    color: var(--accent-color, #4a90d9);
  }
}

.crumb.current {
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  cursor: default;
}

@media (hover: hover) {
  .crumb.current:hover {
    background: none;
    color: var(--text-primary, #1a1a1a);
  }
}

/* ── Project-external browsing ──────────────────────────────────────────────
   Orange is the established "outside the project" colour (see
   annotation-buttons.css / code-viewer.css). Here it marks the two things that
   change meaning once you leave the project: the Home crumb no longer means
   "the browsed tree's root" but "back to the project", and the extra crumb on
   its left is the filesystem root. Colouring them apart keeps the two adjacent
   roots from reading as the same control. */
.crumb.crumb-home.external {
  color: var(--color-orange, #d9730d);
}

@media (hover: hover) {
  .crumb.crumb-home.external:hover {
    color: var(--color-orange, #d9730d);
    background: color-mix(in srgb, var(--color-orange, #d9730d) 15%, transparent);
  }
}

.crumb.crumb-fs-root {
  color: var(--text-muted, #999);
}

@media (hover: hover) {
  .crumb.crumb-fs-root:hover {
    background: var(--bg-secondary, #e0e0e0);
    color: var(--text-primary, #1a1a1a);
  }
}

.crumb-sep {
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.crumb-copy-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  padding: calc(3 * var(--dp)) var(--space-3);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--duration-base), color var(--duration-base);
}
@media (hover: hover) {
  .crumb-copy-btn:hover {
    background: var(--bg-secondary, #e0e0e0);
    color: var(--accent-color, #4a90d9);
  }
}</style>
