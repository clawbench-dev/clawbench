<template>
  <!--
    One row of a message index / conversation TOC.

    Shared by two hosts so their rows can never drift apart:
      - UserMsgIndexDrawer.vue (the in-app conversation index, a BottomSheet)
      - SessionShareView.vue   (the public conversation-share TOC rail/drawer)

    Purely presentational: the host owns the list, filtering and scrolling; this
    component renders one row and emits `select` when it is activated.
  -->
  <div
    class="msg-item"
    :class="{
      active,
      'msg-item-active': navActive,
      'msg-item--assistant': msg.role === 'assistant',
      'msg-item--system': msg.role === 'system',
      'msg-item--node': variant === 'node',
      'msg-item--body': variant === 'body',
    }"
    :aria-current="active || undefined"
    :tabindex="variant === 'row' ? 0 : -1"
    role="button"
    @click="$emit('select', msg)"
    @keydown.enter="$emit('select', msg)"
  >
    <span v-if="variant !== 'body'" class="msg-node">
      <span class="msg-index">{{ index }}</span>
    </span>
    <div v-if="variant !== 'node'" class="msg-body">
      <span
        class="msg-role-tag"
        :class="roleClass"
        :title="roleLabel"
        :aria-label="roleLabel"
      >
        <!-- Assistant rows show the ACTUAL speaker's agent icon when the host
             can resolve one; otherwise the generic Bot. User rows always keep
             the generic User glyph (the human is not an agent). System rows
             (group membership events) get one unified Megaphone glyph so they
             read as announcements and can never be mistaken for a user turn.
             AgentIcon uses `md` (18px) because the chip's content box is exactly
             18px (20px − 2×1px border): `sm` (14px) left a 2px gap on each side
             that made the icon read as smaller than its chip. -->
        <AgentIcon
          v-if="msg.role === 'assistant' && speaker"
          :backend="speaker.backend"
          :name="speaker.name"
          :avatar="speaker.avatar"
          size="md"
        />
        <Bot v-else-if="msg.role === 'assistant'" :size="16" />
        <Megaphone v-else-if="msg.role === 'system' || delegated" :size="16" />
        <User v-else :size="16" />
      </span>
      <span class="msg-text" :class="{ 'msg-text--muted': isPlaceholder }" v-html="rowHighlight"></span>
      <!-- Marks a message that has a /btw side question anchored to it. An
           icon rather than text, so the row stays one line and scannable; the
           meaning lives in title/aria-label like the role chip above. -->
      <span
        v-if="hasBtw"
        class="msg-btw-mark"
        :title="btwLabel"
        :aria-label="btwLabel"
      >
        <MessageCircleQuestion :size="12" />
      </span>
      <span v-if="showTime && msg.createdAt" class="msg-time">{{ formatRelativeTime(msg.createdAt) }}</span>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Bot, User, Megaphone, MessageCircleQuestion } from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { assistantIndexText, formatIndexMsg } from '@/utils/userMsgIndexUtils.ts'
import { highlightText } from '@/utils/searchUtils'
import { formatRelativeTime } from '@/utils/format.ts'
import type { SpeakerIdentity } from '@/utils/speakerIdentity'
import { delegateLabel } from '@/components/delegate/message'

interface IndexMsg {
  source?: string
  id?: number | string
  role?: string
  preview?: string
  content?: string
  createdAt?: string
  blocks?: Array<{ type?: string; text?: string }>
  files?: Array<string | { path?: string }>
  /** Speaker's group-member row id (group chats); empty for single-agent. */
  agentId?: string
}

const props = withDefaults(defineProps<{
  msg: IndexMsg
  /** 1-based ordinal shown in the timeline node. */
  index: number
  /** The message currently in view (scroll-spy / conversation position). */
  active?: boolean
  /** Keyboard-navigation cursor (the in-app drawer's ↑/↓ selection). */
  navActive?: boolean
  /** Query used to wrap matches in <mark>; empty renders plain escaped text. */
  searchQuery?: string
  /** Hide the timestamp column (used where rows are narrower, e.g. the share TOC). */
  showTime?: boolean
  /**
   * Whether a /btw side question is anchored to this message. The host decides
   * (it owns the anchors); the share TOC has no such data and leaves it false,
   * so no marker renders there.
   */
  hasBtw?: boolean
  /**
   * Resolves a message's `agentId` to the speaker's identity, so the role chip
   * can show the real agent icon instead of a generic Bot. The host owns the
   * data (roster / session agent); absent means "always generic Bot". The
   * component stays presentational — it never imports a group composable.
   */
  resolveSpeaker?: ((agentId: string) => SpeakerIdentity | null) | null
  /**
   * Which part of the row to render.
   *
   * `row` (default) is the full index row. The two partial variants exist for
   * the chat-area navigation rail, which paints the SAME node (and the SAME row
   * surface) in two separate layers:
   *   - `node` → only the timeline node. The rail stacks these at its own
   *     spacing and draws the connector itself, because the connector must run
   *     through a scrollable column rather than between adjacent DOM rows.
   *   - `body` → only the preview text, used as the hover card's row.
   * Splitting them keeps ONE definition of the node and row styling, so the
   * rail can never drift from the conversation index it mirrors.
   */
  variant?: 'row' | 'node' | 'body'
}>(), {
  active: false,
  navActive: false,
  searchQuery: '',
  showTime: true,
  hasBtw: false,
  resolveSpeaker: null,
  variant: 'row',
})

defineEmits<{ select: [msg: IndexMsg] }>()

const { t } = useI18n()

/** Visible labels the rows may render; both are searchable. */
const rowLabels = computed(() => ({
  attachment: t('chat.messageList.userMsgIndexAttachment'),
  noText: t('chat.messageList.conversationIndexNoText'),
}))

/** Whether a row renders its "no text" placeholder (dimmed styling). */
const isPlaceholder = computed(
  () => props.msg.role === 'assistant' && !assistantIndexText(props.msg),
)

/**
 * The role chip shows only an icon, so the label lives in title/aria-label —
 * otherwise the role would be invisible to screen readers and to anyone who
 * cannot tell the glyphs apart. System rows (group membership events) get their
 * own label so they are never read as a user turn.
 */
const delegated = computed(() => props.msg.role === 'user' && props.msg.source === 'delegate')
const roleLabel = computed(() => {
  if (delegated.value) return t(delegateLabel(props.msg.content))
  if (props.msg.role === 'assistant') return t('chat.messageList.conversationIndexRoleAssistant')
  if (props.msg.role === 'system') return t('chat.messageList.conversationIndexRoleSystem')
  return t('chat.messageList.conversationIndexRoleUser')
})

/** The chip's role modifier class. A system row is neither user nor assistant. */
const roleClass = computed(() => {
  if (props.msg.role === 'assistant') return 'role-assistant'
  if (props.msg.role === 'system' || delegated.value) return 'role-system'
  return 'role-user'
})

/** Row display text with the active query's matches wrapped in <mark>. */
const rowHighlight = computed(() =>
  highlightText(delegated.value ? roleLabel.value : formatIndexMsg(props.msg, rowLabels.value), props.searchQuery),
)

/** Tooltip/label for the /btw marker (icon-only, so the text must live here). */
const btwLabel = computed(() => t('chat.btw.anchorTitle'))

/**
 * The speaker's identity for this row, or null to render the generic Bot.
 * Only assistant rows have a speaker (a user message is the human, not an
 * agent), and the host must have supplied a resolver.
 */
const speaker = computed<SpeakerIdentity | null>(() => {
  if (props.msg.role !== 'assistant') return null
  const resolve = props.resolveSpeaker
  if (typeof resolve !== 'function') return null
  return resolve(props.msg.agentId || '') || null
})
</script>

<style scoped>
/* ── Message items ──
   Each row is exactly ONE line: the role chip, the (ellipsised) preview and
   the timestamp sit side by side. `--rail-punch` is the row's own opaque
   background, used by the node to mask the rail running behind it — it must
   track every row background below, or the node shows a mismatched halo.
   `--msg-row-bg` lets a host override the surface the rows sit on (the share
   TOC rail uses --bg-primary; the in-app drawer keeps --bg-secondary). */
.msg-item {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-6);
  padding: calc(8 * var(--dp)) var(--space-4) calc(8 * var(--dp)) calc(12 * var(--dp));
  border-radius: var(--radius-lg);
  cursor: pointer;
  transition: background var(--duration-base) ease;
  -webkit-tap-highlight-color: transparent;
  --rail-punch: var(--msg-row-bg, var(--bg-secondary));
}

/* Timeline rail — one continuous 2px line through the node centres. Each row
   draws a SOLID segment so consecutive rows join seamlessly (a per-row gradient
   would fade the line at every row boundary, which reads as a broken rail).
   Only the first/last rows are trimmed, so the rail starts and ends on a node
   instead of dangling past the list. */
.msg-item::before {
  content: '';
  position: absolute;
  left: calc(22 * var(--dp));
  top: 0;
  bottom: 0;
  width: calc(2 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 26%, transparent);
}

.msg-item:first-child::before {
  top: 50%;
}

.msg-item:last-child::before {
  bottom: 50%;
}

/* A lone row has no rail to draw between nodes. */
.msg-item:first-child:last-child::before {
  display: none;
}

@media (hover: hover) {
  .msg-item:hover {
    border-radius: 0;
    --rail-punch: color-mix(in srgb, var(--text-primary) 5%, var(--msg-row-bg, var(--bg-secondary)));
    background: var(--rail-punch);
  }
  .msg-item:hover .msg-node {
    background: color-mix(in srgb, var(--accent-color) 16%, var(--msg-row-bg, var(--bg-secondary)));
    border-color: color-mix(in srgb, var(--accent-color) 34%, transparent);
  }
}

.msg-item:active {
  opacity: var(--opacity-soft);
}

.msg-item.active {
  border-radius: 0;
  --rail-punch: color-mix(in srgb, var(--accent-color) 10%, var(--msg-row-bg, var(--bg-secondary)));
  background: var(--rail-punch);
  box-shadow: inset calc(3 * var(--dp)) 0 0 var(--accent-color);
}

.msg-item-active {
  --rail-punch: color-mix(in srgb, var(--text-primary) 7%, var(--msg-row-bg, var(--bg-secondary)));
  background: var(--rail-punch);
}

/* ── Partial variants for the chat-area navigation rail ──
   The rail paints the node and the preview in two separate layers (the node
   column has to scroll independently of the hover card), so each variant drops
   the half it does not own. Everything that defines their LOOK — node size,
   border, number type, row surface, active/lit states — stays in the rules
   above and below, unchanged. */

/* Node only: the rail positions it absolutely and draws the connector itself,
   so the row box must contribute no surface, padding or line of its own. */
.msg-item--node {
  padding: 0;
  gap: 0;
  border-radius: 0;
}

.msg-item--node::before {
  display: none;
}

/* The node layer never paints a row surface — not on hover, not when active.
   Only the node itself changes, which is what the index shows when its rows sit
   on the host's own background. */
.msg-item--node,
.msg-item--node:hover,
.msg-item--node.active {
  background: none;
  box-shadow: none;
}

.msg-item--node:hover {
  --rail-punch: var(--msg-row-bg, var(--bg-secondary));
}

/* Preview only: no node in this layer, so the row keeps the index row's
   horizontal rhythm but fills the host's row height instead of adding the
   index's vertical padding on top of it.
   `--msg-row-pad-start` / `--msg-row-pad-end` are the host's room for the node
   column it paints over this row — the rail may put that column on either side. */
.msg-item--body {
  padding: 0 var(--msg-row-pad-end, var(--space-4)) 0 var(--msg-row-pad-start, var(--space-6));
}

.msg-item--body::before {
  display: none;
}

/* Pointer-lit row. The rail owns the pointer and it can be over either layer,
   so hover cannot come from `:hover` on the element itself — the host sets this
   class on the preview row AND the node nearest the pointer. */
.msg-item--body.msg-item--lit {
  /* `--msg-row-lit-strength` lets the host calibrate how loud the lit row is:
     the rail needs more than the index drawer's 5%, because there the row is
     lit by the pointer resting ON it, while here it is lit by proxy from the
     axis — with no other cue on the row itself. */
  --rail-punch: color-mix(in srgb, var(--accent-color) var(--msg-row-lit-strength, 5%), var(--msg-row-bg, var(--bg-secondary)));
  background: var(--rail-punch);
}

.msg-item--node.msg-item--lit .msg-node {
  background: color-mix(in srgb, var(--accent-color) 16%, var(--msg-row-bg, var(--bg-secondary)));
  border-color: color-mix(in srgb, var(--accent-color) 34%, transparent);
}

/* Active (the message in view) wins over lit: the solid accent node plus the
   accent-tinted row with its 3px start bar, exactly as the index drawer draws
   it. Declared after the partial-variant overrides so it still applies. */
.msg-item.active .msg-node {
  background: var(--accent-color);
  border-color: var(--accent-color);
}

/* ── Timeline node (number badge) ── */
.msg-node {
  position: relative;
  z-index: 1;
  flex-shrink: 0;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  background: var(--msg-row-bg, var(--bg-secondary));
  border: 1.5px solid color-mix(in srgb, var(--text-muted) 45%, transparent);
  box-shadow: 0 0 0 calc(3 * var(--dp)) var(--rail-punch);
  transition: background var(--duration-base), border-color var(--duration-base), color var(--duration-base);
}

.msg-item.active .msg-node {
  background: var(--accent-color);
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(3 * var(--dp)) var(--rail-punch);
}

.msg-index {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-bold);
  color: var(--text-secondary);
  line-height: 1;
  transition: color var(--duration-base);
}

.msg-item.active .msg-index {
  color: #fff;
}

.msg-item.active .msg-text {
  color: var(--accent-color, #0066cc);
}

/* ── Message body (single line: role chip · preview · time) ── */
.msg-body {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
}

/* Role chip: an icon-only square, sized to match the timeline node so the two
   columns of the row line up. The role name lives in title/aria-label.
   The content box is 18px (20px − 2×1px border) and the icon fills it exactly
   (AgentIcon `md`=18px) so there is no gap around the glyph; overflow:hidden
   clips the icon's square corners to the chip's radius (a transparent-corner
   brand SVG would otherwise poke past the rounded border). */
.msg-role-tag {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid transparent;
  overflow: hidden;
}

.msg-role-tag.role-user {
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border-color: color-mix(in srgb, var(--accent-color) 24%, transparent);
}

.msg-role-tag.role-assistant {
  color: var(--text-secondary);
  background: color-mix(in srgb, var(--text-secondary) 12%, transparent);
  border-color: color-mix(in srgb, var(--text-secondary) 24%, transparent);
}

/* System rows (group membership events) carry the same neutral tone as the
   in-app .chat-system-row pill, so the chip reads as an announcement rather
   than a participant. The Megaphone glyph is the single marker shared with the
   chat body and the share-selection dialog. */
.msg-role-tag.role-system {
  color: var(--text-muted);
  background: color-mix(in srgb, var(--text-muted) 12%, transparent);
  border-color: color-mix(in srgb, var(--text-muted) 24%, transparent);
}

/* The row's only flexible element: everything past one line is clipped with an
   ellipsis, so every row keeps the same height regardless of message length. */
.msg-text {
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  line-height: var(--line-height-normal);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Placeholder rows (an assistant turn with no text) read as secondary. */
.msg-text--muted {
  color: var(--text-muted);
  font-style: italic;
}

/* Assistant rows use a lighter node outline so the two roles are
   distinguishable even when the row is not the active one. */
.msg-item--assistant .msg-node {
  border-color: color-mix(in srgb, var(--text-muted) 28%, transparent);
}

/* System rows read as announcements: a muted preview plus a dashed node
   outline, mirroring the neutral centered pill the chat body renders. */
.msg-item--system .msg-node {
  border-style: dashed;
  border-color: color-mix(in srgb, var(--text-muted) 38%, transparent);
}

.msg-item--system .msg-text {
  color: var(--text-muted);
}

.msg-text :deep(mark) {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 40%, transparent);
  color: inherit;
  border-radius: var(--radius-xs);
  padding: 0 1px;
}

/* /btw marker: sits between the preview and the timestamp. Colour follows the
   accent (the same hue the chat-area anchor uses) so the two read as the same
   feature; flex-shrink:0 keeps it from being squeezed when the preview is long. */
.msg-btw-mark {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  color: var(--accent-color);
  line-height: 1;
}

.msg-time {
  display: inline-flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  flex-shrink: 0;
  font-size: calc(10.5 * var(--dp));
  color: var(--text-muted, #999);
  line-height: 1;
  letter-spacing: calc(0.2 * var(--dp));
}

.msg-time::before {
  content: '';
  width: calc(3 * var(--dp));
  height: calc(3 * var(--dp));
  border-radius: 50%;
  background: var(--border-color);
}
</style>

<style>
/* Dark theme override — non-scoped for the [data-theme] selector. Softer mark
   fill keeps highlighted query text readable on dark backgrounds. */
[data-theme-base="dark"] .msg-text mark {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 28%, transparent);
  color: inherit;
}
</style>
