<script setup lang="ts">
// 确认框宿主：挂在 App.vue 根上，配合 lib/confirm.ts 使用
import AppButton from './AppButton.vue'
import AppDialog from './AppDialog.vue'
import { confirmState, settleConfirm } from '../lib/confirm'
</script>

<template>
  <AppDialog
    v-if="confirmState"
    :title="confirmState.title"
    :subtitle="confirmState.message"
    :width="420"
    @close="settleConfirm(false)"
  >
    <template #footer>
      <span class="spacer" />
      <AppButton size="sm" @click="settleConfirm(false)">
        {{ confirmState.cancelText }}
      </AppButton>
      <AppButton
        size="sm"
        :variant="confirmState.danger ? 'danger' : 'primary'"
        @click="settleConfirm(true)"
      >
        {{ confirmState.okText }}
      </AppButton>
    </template>
  </AppDialog>
</template>

<style scoped>
.spacer {
  flex: 1;
}
</style>