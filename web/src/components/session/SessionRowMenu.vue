<template>
  <!-- Session row menu (pin/rename/tags/move/share/archive/delete) + the three
       dialogs it opens. Shared by the project list and the global list so the
       two menus cannot drift apart. Reuses the shared file-manager context
       menu (.context-menu / .context-menu-item in css/components.css) so
       positioning, styling and viewport clamping stay in one place. -->
  <Teleport to="body">
    <div v-if="actions.contextMenu.visible" class="context-menu visible" :style="{ left: actions.contextMenu.x + 'px', top: actions.contextMenu.y + 'px' }" @click.stop @contextmenu.prevent.stop>
      <div class="context-menu-item" @click.stop="actions.togglePin(actions.contextMenu.sessionId, actions.contextMenu.pinned)">
        <component :is="actions.contextMenu.pinned ? PinOff : Pin" :size="14" />
        {{ actions.contextMenu.pinned ? t('common.unpin') : t('common.pin') }}
      </div>
      <div class="context-menu-item" @click.stop="actions.renameSessionFromMenu(actions.contextMenu.sessionId)">
        <PencilLine :size="14" />
        {{ t('common.rename') }}
      </div>
      <div class="context-menu-item" @click.stop="actions.openTagDialogFromMenu(actions.contextMenu.sessionId)">
        <Tags :size="14" />
        {{ t('common.setTags') }}
      </div>
      <!-- Re-bind the conversation to another existing project, history kept
           (issue #685). A group moves as a whole (timeline + all member rows);
           task executions belong to their task and do not get this entry. -->
      <div
        v-if="actions.canMoveFromMenu.value"
        class="context-menu-item"
        data-menu-item="move-project"
        @click.stop="actions.openMoveDialogFromMenu(actions.contextMenu.sessionId)"
      >
        <FolderInput :size="14" />
        {{ t('sessionMove.title') }}
      </div>
      <!-- Doubles as the share-state indicator (mirrors the file header's
           "Share link" item): highlighted, with a trailing check, when this
           conversation already has a live public link. Gone entirely when the
           分享 master switch is off. -->
      <div
        v-if="actions.shareAllowed.value && actions.canShareFromMenu.value"
        class="context-menu-item"
        :class="{ active: actions.isSessionShared(actions.contextMenu.sessionId) }"
        @click.stop="actions.openShareDialogFromMenu(actions.contextMenu.sessionId)"
      >
        <MessageSquareShare :size="14" />
        {{ t('sessionShare.button') }}
        <span v-if="actions.isSessionShared(actions.contextMenu.sessionId)" class="wrap-check">✓</span>
      </div>
      <div class="context-menu-item" @click.stop="actions.archiveFromMenu(actions.contextMenu.sessionId)">
        <Archive :size="14" />
        {{ t('common.archive') }}
      </div>
      <div class="context-menu-divider" />
      <div class="context-menu-item danger" @click.stop="actions.destroyFromMenu(actions.contextMenu.sessionId)">
        <Trash2 :size="14" />
        {{ t('chat.actions.destroySession') }}
      </div>
    </div>
    <!-- Full-viewport click-catcher: one tap/click anywhere dismisses the menu. -->
    <div v-if="actions.contextMenu.visible" class="ctx-overlay" @click="actions.closeContextMenu" />
  </Teleport>

  <SessionMoveDialog
    :open="actions.moveDialog.open"
    :session-id="actions.moveDialog.sessionId"
    :current-path="actions.moveDialog.currentPath"
    :project-path="actions.moveDialog.projectPath"
    @close="actions.moveDialog.open = false"
    @moved="actions.handleSessionMoved"
  />
  <SessionTagDialog
    :open="actions.tagDialog.open"
    :session-id="actions.tagDialog.sessionId"
    :project-path="actions.tagDialog.projectPath"
    :initial-tags="actions.tagDialog.initialTags"
    :session-title="actions.tagDialog.sessionTitle"
    @close="actions.tagDialog.open = false"
  />
  <SessionShareDialog
    :open="actions.shareDialog.open"
    :session-id="actions.shareDialog.sessionId"
    :project-path="actions.shareDialog.projectPath"
    @close="actions.shareDialog.open = false"
  />
</template>

<script setup>
import { useI18n } from 'vue-i18n'
import { Archive, Pin, PinOff, PencilLine, MessageSquareShare, Tags, Trash2, FolderInput } from 'lucide-vue-next'
import SessionMoveDialog from '@/components/session/SessionMoveDialog.vue'
import SessionTagDialog from '@/components/session/SessionTagDialog.vue'
import SessionShareDialog from '@/components/session/SessionShareDialog.vue'

const { t } = useI18n()

defineProps({
  /** The object returned by useSessionRowActions(). */
  actions: { type: Object, required: true },
})
</script>
