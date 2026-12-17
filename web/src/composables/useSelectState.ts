import { ref } from 'vue'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'

/** One selectable option as the server sends it: an id, the agent's own label,
 *  and (once the host has classified it) the shared level. */
export interface SelectOption {
    id: string
    name: string
    level?: string
}

/**
 * SelectState represents a unified select-one-from-many state.
 * Used to generalize mode and thinking effort handling.
 *
 * @param category - The category name (e.g., "mode", "thought_level")
 * @param loadPrefFn - Function to load persisted preference for this category.
 *   Receives the current model id when the caller knows it, so a preference
 *   that is scoped per model (thinking effort, issue #552) can be resolved.
 */
export function createSelectState(
    category: string,
    loadPrefFn: (agentId: string, modelId?: string) => string | null,
) {
    const currentId = ref('')
    const currentName = ref('')
    // `level` 两类选项都有（模式是权限档位，思考强度是粗细档位），但都是可选的：
    // 服务端认不出的那一项就没有档位，界面显示原文。
    const available = ref<SelectOption[]>([])

    /**
     * 一个选项在界面上该叫什么。
     *
     * 两类选项各走各的翻译规则（同一个状态对象被共用，所以必须按 category
     * 分开——否则模式会去查一张强度表，反之亦然），但结构完全一致：有档位
     * 用档位名，没有档位查兜底表，都查不到显示原文。
     */
    function labelOf(item: SelectOption | undefined, fallbackId: string): string {
        if (!item) return fallbackId
        const label = category === 'mode' ? modeDisplayName(item) : effortDisplayName(item)
        return label || fallbackId
    }

    /** Resolve the display name for a given id from available items. */
    function resolveName(id: string): string {
        return labelOf(available.value.find(item => item.id === id), id)
    }

    /** Update current id and available items (full state update). */
    function update(id: string, items: SelectOption[]) {
        if (id) {
            currentId.value = id
            currentName.value = labelOf(items.find(m => m.id === id), id)
        }
        if (items.length > 0) {
            available.value = items
        }
    }

    /** Update available items without changing the current selection. */
    function updateAvailable(items: SelectOption[]) {
        if (items.length > 0) {
            available.value = items
            // Resolve name if id was set before items arrived
            if (currentId.value) {
                currentName.value = resolveName(currentId.value)
            }
        }
    }

    /** Clear all state. Fixes the bug where clearThinkingEffortState
     *  did not clear currentId (only cleared available and currentName). */
    function clear() {
        currentId.value = ''
        currentName.value = ''
        available.value = []
    }

    /** Sync state from server data (REST API or SSE event).
     *  Preserves user's selection when server returns empty currentId. */
    function syncFromData(valueFromServer: string, availableItems: SelectOption[]) {
        if (valueFromServer) {
            currentId.value = valueFromServer
            currentName.value = labelOf(availableItems.find(l => l.id === valueFromServer), valueFromServer)
        }
        if (availableItems.length > 0) {
            available.value = availableItems
            // Resolve name if currentId was set before items arrived
            if (currentId.value && !currentName.value) {
                currentName.value = resolveName(currentId.value)
            }
        }
    }

    /** Load persisted preference for the given agent (and model, when the
     *  preference is model-scoped). */
    function loadPref(agentId: string, modelId?: string) {
        if (!agentId) return
        const pref = loadPrefFn(agentId, modelId)
        if (pref) {
            currentId.value = pref
        }
    }

    /** Sync from server data, then fall back to persisted preference if currentId is still empty.
     *  Resolves currentName after fallback. Used for SSE events and loadHistory/switchSession. */
    function syncAndFallback(valueFromServer: string, availableItems: SelectOption[], agentId: string, modelId?: string) {
        syncFromData(valueFromServer, availableItems)
        if (!currentId.value) {
            loadPref(agentId, modelId)
            if (currentId.value && !currentName.value) {
                currentName.value = resolveName(currentId.value)
            } else if (!currentId.value) {
                currentName.value = ''
            }
        }
    }

    return {
        category,
        currentId,
        currentName,
        available,
        update,
        updateAvailable,
        clear,
        syncFromData,
        syncAndFallback,
        loadPref,
    }
}
