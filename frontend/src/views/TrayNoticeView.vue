<script setup lang="ts">
import { computed } from 'vue'
import { useAppStore } from '../stores/app'

// 托盘提醒共用文字展示，支持通用通知与关键词命中内容。
const store = useAppStore()
const message = computed(() => store.trayNotice)
</script>

<template>
  <main class="tray-notice" role="status" aria-live="polite">
    <span class="tray-notice-mark" aria-hidden="true">♪</span>
    <div class="tray-notice-copy">
      <strong>芙宁娜桌宠</strong>
      <p>{{ message }}</p>
    </div>
  </main>
</template>

<style scoped>
/* 通用通知可能包含多行正文，保留两行阅读空间并限制窗口内溢出。 */
.tray-notice-copy p {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  white-space: pre-line;
}
</style>
