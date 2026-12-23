<template>
  <slot />
</template>

<script setup lang="ts">
import { computed, provide, type PropType } from 'vue'
import { OVERLAY_SCOPE_KEY } from '@/composables/overlayScope'

/**
 * Provides an overlay scope without adding a DOM wrapper.
 *
 * Used where the scope target already exists in the parent template (e.g.
 * `.col-right`): the parent binds the target element to a ref and passes it
 * here; every descendant component (and root-mounted overlay component placed
 * inside this provider) resolves the same target through inject.
 */
const props = defineProps({
  target: {
    type: Object as PropType<HTMLElement | null>,
    default: null,
  },
})

provide(OVERLAY_SCOPE_KEY, {
  target: computed(() => props.target),
})
</script>
