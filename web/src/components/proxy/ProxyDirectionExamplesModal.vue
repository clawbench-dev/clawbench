<template>
  <ModalDialog :open="open" size="wide" @close="handleClose">
    <template #header>
      <Lightbulb :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ t('proxy.examplesTitle') }}</span>
    </template>

    <div class="examples-body">
      <p class="examples-sub">{{ t('proxy.examplesSub') }}</p>

      <!-- Example 1: forward -->
      <section class="example">
        <h3 class="example-title">{{ t('proxy.exampleForwardTitle') }}</h3>
        <p class="example-lead">{{ t('proxy.exampleForwardLead') }}</p>

        <div class="flow">
          <div class="zone">
            <div class="zone-name">{{ t('proxy.exampleZoneOutside') }}</div>
            <div class="zone-body">
              <div class="node">
                <MonitorSmartphone :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleClient') }}</b>
                <small>{{ t('proxy.exampleClientSub') }}</small>
              </div>
            </div>
          </div>

          <div class="tunnel"><span>{{ t('proxy.exampleTunnelClientFirst') }}</span></div>

          <div class="zone">
            <div class="zone-name">{{ t('proxy.exampleZoneOffice') }}</div>
            <div class="zone-body">
              <div class="node">
                <Server :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleServer') }}</b>
                <small>{{ t('proxy.exampleServerSub') }}</small>
              </div>
              <div class="same"><span>{{ t('proxy.exampleZoneSame') }}</span></div>
              <div class="node">
                <Router :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleRouter') }}</b>
                <small>192.168.1.1</small>
              </div>
            </div>
          </div>
        </div>
      </section>

      <!-- Example 2: reverse -->
      <section class="example">
        <h3 class="example-title">{{ t('proxy.exampleReverseTitle') }}</h3>
        <p class="example-lead">{{ t('proxy.exampleReverseLead') }}</p>

        <div class="flow">
          <div class="zone">
            <div class="zone-name">{{ t('proxy.exampleZoneServer') }}</div>
            <div class="zone-body">
              <div class="node">
                <Bot :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleServer') }}</b>
                <small>{{ t('proxy.exampleAiServerSub') }}</small>
              </div>
            </div>
          </div>

          <div class="tunnel"><span>{{ t('proxy.exampleTunnelBridgeFirst') }}</span></div>

          <div class="zone">
            <div class="zone-name">{{ t('proxy.exampleZoneLab') }}</div>
            <div class="zone-body">
              <div class="node">
                <HardDrive :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleBridge') }}</b>
                <small>{{ t('proxy.exampleBridgeSub') }}</small>
              </div>
              <div class="same"><span>{{ t('proxy.exampleZoneSame') }}</span></div>
              <div class="node">
                <Cpu :size="22" class="node-ico" aria-hidden="true" />
                <b>{{ t('proxy.exampleDevice') }}</b>
                <small>{{ t('proxy.exampleDeviceSub') }}</small>
              </div>
            </div>
          </div>
        </div>
      </section>
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn-primary" data-action="proxy-examples-close" @click="handleClose">
        {{ t('common.close') }}
      </button>
    </template>
  </ModalDialog>
</template>

<script setup>
import { useI18n } from 'vue-i18n'
import ModalDialog from '@/components/common/ModalDialog.vue'
import { Lightbulb, MonitorSmartphone, Server, Router, Bot, HardDrive, Cpu } from 'lucide-vue-next'

const { t } = useI18n()
defineProps({ open: { type: Boolean, default: false } })
const emit = defineEmits(['close'])
function handleClose() {
  emit('close')
}
</script>

<style scoped>
.examples-body {
  padding: calc(12 * var(--dp)) calc(16 * var(--dp));
  display: flex;
  flex-direction: column;
  gap: calc(16 * var(--dp));
}

.examples-sub {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.example {
  display: flex;
  flex-direction: column;
  gap: calc(6 * var(--dp));
}

.example-title {
  margin: 0;
  font-size: var(--font-size-base);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.example-lead {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

/* Flow: zones (one network each) with the tunnel between them. */
.flow {
  display: flex;
  align-items: stretch;
  margin-top: calc(6 * var(--dp));
}

.zone {
  flex: 1 1 0;
  min-width: 0;
  border: 1px dashed var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  padding: calc(8 * var(--dp)) calc(10 * var(--dp)) calc(12 * var(--dp));
}

.zone-name {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  margin: 0 0 calc(8 * var(--dp)) calc(2 * var(--dp));
}

.zone-body {
  display: flex;
  align-items: stretch;
}

.node {
  flex: 1 1 0;
  min-width: 0;
  border: 1.5px solid var(--border-color);
  border-radius: var(--radius-md);
  padding: calc(12 * var(--dp)) calc(8 * var(--dp)) calc(10 * var(--dp));
  text-align: center;
  background: var(--bg-primary);
}

.node-ico {
  display: block;
  margin: 0 auto calc(6 * var(--dp));
  color: var(--accent-color);
}

.node b {
  display: block;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.node small {
  display: block;
  margin-top: calc(2 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: 1.4;
}

/* Two nodes inside one network. */
.same {
  flex: 0 0 calc(72 * var(--dp));
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.same::before {
  content: "";
  position: absolute;
  left: calc(6 * var(--dp));
  right: calc(6 * var(--dp));
  top: 50%;
  border-top: 1.5px solid var(--border-color);
}

.same span {
  position: relative;
  background: var(--bg-secondary);
  padding: 0 calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  white-space: nowrap;
}

/* The tunnel between two networks. */
.tunnel {
  flex: 0 0 calc(112 * var(--dp));
  position: relative;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-xs);
  color: var(--accent-color);
}

.tunnel::before {
  content: "";
  position: absolute;
  left: calc(6 * var(--dp));
  right: calc(6 * var(--dp));
  top: 50%;
  border-top: 2px dashed var(--accent-color);
}

.tunnel span {
  position: relative;
  background: var(--bg-primary);
  padding: 0 calc(6 * var(--dp));
  border-radius: var(--radius-xs);
  white-space: nowrap;
}

@media (max-width: 700px) {
  .flow {
    flex-direction: column;
  }
  .tunnel {
    flex: 0 0 calc(40 * var(--dp));
  }
  .tunnel::before {
    left: 50%;
    right: auto;
    top: calc(4 * var(--dp));
    bottom: calc(4 * var(--dp));
    border-top: 0;
    border-left: 2px dashed var(--accent-color);
  }
  .zone-body {
    flex-direction: column;
  }
  .same {
    flex: 0 0 calc(30 * var(--dp));
  }
  .same::before {
    left: 50%;
    right: auto;
    top: calc(4 * var(--dp));
    bottom: calc(4 * var(--dp));
    border-top: 0;
    border-left: 1.5px solid var(--border-color);
  }
}
</style>
