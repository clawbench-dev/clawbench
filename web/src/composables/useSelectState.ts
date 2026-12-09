import { ref } from 'vue'
import { modeDisplayName } from '@/utils/modeDisplay'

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
    // `tier` 只有模式才有（权限档位），思考档位没有这一项，所以是可选的：
    // 同一个状态对象被两类选项共用，加档位不能影响另一类。
    const available = ref<Array<{ id: string; name: string; tier?: number }>>([])

    /**
     * 一个选项在界面上该叫什么。
     *
     * 模式走 modeDisplayName（有档位就显示档位名，认不出就用原名）；
     * 思考档位没有档位概念，照旧用它自己的名字。这个状态对象是共用的，
     * 所以必须按 category 分开，否则思考档位会去查一张它永远不会命中的表。
     */
    function labelOf(item: { id: string; name?: string; tier?: number } | undefined, fallbackId: string): string {
        if (!item) return fallbackId
        if (category === 'mode') return modeDisplayName(item) || fallbackId
        return item.name || fallbackId
    }

    /** Resolve the display name for a given id from available items. */
    function resolveName(id: string): string {
        return labelOf(available.value.find(item => item.id === id), id)
    }

    /** Update current id and available items (full state update). */
    function update(id: string, items: Array<{ id: string; name: string; tier?: number }>) {
        if (id) {
            currentId.value = id
            currentName.value = labelOf(items.find(m => m.id === id), id)
        }
        if (items.length > 0) {
            available.value = items
        }
    }

    /** Update available items without changing the current selection. */
    function updateAvailable(items: Array<{ id: string; name: string; tier?: number }>) {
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
    function syncFromData(valueFromServer: string, availableItems: Array<{ id: string; name: string; tier?: number }>) {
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
    function syncAndFallback(valueFromServer: string, availableItems: Array<{ id: string; name: string; tier?: number }>, agentId: string, modelId?: string) {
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
