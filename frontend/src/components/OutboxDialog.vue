<script setup lang="ts">
// OutboxDialog.vue — 出站箱面板(手动上传闭环:清单 → 手工搬运 → 检查)。
// 面向 423 网盘:手动上传只加密+记账,产物在本地 outbox/;用户按 DestPath
// 把产物文件名原样搬上网盘(网盘官方客户端/网页),回来点「检查」经 WebDAV
// 收账——远端已有且大小相符即转已上传并删本地产物。与 CLI outbox 同一机制,
// push(择机重传)/discard(放弃一笔)仍走 CLI。
import { onMounted, ref } from 'vue'
import { outbox, loadOutbox, verifyOutbox, openOutboxDir } from '../store'
import { transfer } from '../../wailsjs/go/models'
import { humanSize } from '../format'

const emit = defineEmits<{ close: [] }>()
const checking = ref(false)
const results = ref<transfer.VerifyResult[] | null>(null)

// verify 动作 → 可读处置说明(与后端 VerifyResult.Action 一一对应)
const ACTION_TEXT: Record<string, string> = {
  ready: '已收账:远端已有,转已上传',
  missing: '远端尚无此对象:搬运后再检查',
  'size-mismatch': '远端大小不符(疑似传输不完整):清掉远端对象后重传',
  'no-artifact': '本地产物缺失:删除该记录后重新手动上传',
  'unowned-cleaned': '无主产物已清理(对应记录已不存在)',
}

const KIND_TEXT: Record<string, string> = {
  file: '文件',
  cover: '封面',
  'folder-cover': '目录封面',
}

const totalBytes = () => outbox.items.reduce((s, it) => s + (it.Missing ? 0 : it.Size), 0)

async function onVerify() {
  checking.value = true
  results.value = await verifyOutbox()
  checking.value = false
}

onMounted(loadOutbox)
</script>

<template>
  <div class="mask" @click.self="emit('close')">
    <div class="dialog">
      <h3>出站箱(手动上传)</h3>
      <p class="hint">
        手动上传 = 只加密+记账,产物留在本地。手工搬运:点「打开出站箱」,
        <b>source/</b> 子目录的产物传到网盘根目录、<b>covers/</b> 子目录的传到网盘
        covers/ 目录(文件名保持原样,与下表「目标位置」对应),完成后点「检查」收账。
      </p>

      <div class="list">
        <div v-for="it in outbox.items" :key="it.Blob" class="item" :class="{ missing: it.Missing }">
          <div class="line1">
            <span class="kind">{{ KIND_TEXT[it.Kind] ?? it.Kind }}</span>
            <span class="owner" :title="it.Owner">{{ it.Owner }}</span>
            <span class="size">{{ humanSize(it.Size) }}</span>
            <span v-if="it.Missing" class="miss">本地产物缺失</span>
          </div>
          <div class="line2" :title="it.DestPath">目标位置:{{ it.DestPath }}</div>
        </div>
        <div v-if="outbox.items.length === 0" class="empty">
          {{ outbox.loading ? '载入中…' : '出站箱为空——没有待搬运的产物' }}
        </div>
      </div>

      <!-- 上次检查结果:保留到下次检查,逐笔可读 -->
      <div v-if="results" class="results">
        <p class="rhead">上次检查({{ results.length }} 笔):</p>
        <div v-for="r in results" :key="r.Blob" class="rline" :class="r.Action">
          <span class="rblob" :title="r.Blob">{{ r.Blob }}</span>
          <span>{{ ACTION_TEXT[r.Action] ?? r.Action }}<template v-if="r.Detail">({{ r.Detail }})</template></span>
        </div>
      </div>

      <p class="summary" v-if="outbox.items.length > 0">
        共 {{ outbox.items.length }} 笔待搬运,本地产物占用 {{ humanSize(totalBytes()) }}
      </p>

      <div class="row">
        <button @click="openOutboxDir">打开出站箱</button>
        <span class="spacer" />
        <button @click="emit('close')">关闭</button>
        <button class="primary" :disabled="checking || outbox.items.length === 0" @click="onVerify">
          {{ checking ? '检查中…' : '检查(收账)' }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.mask {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: 50;
}

.dialog {
  width: 560px;
  max-height: 80vh;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 12px;
  padding: 20px;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

h3 {
  font-size: 15px;
}

.hint {
  color: var(--dim);
  font-size: 12px;
  line-height: 1.6;
}

.list {
  overflow: auto;
  min-height: 60px;
  max-height: 40vh;
  border: 1px solid var(--line);
  border-radius: var(--radius);
  padding: 4px 0;
}

.item {
  padding: 6px 12px;
  font-size: 13px;
  border-bottom: 1px solid var(--line);
}

.item:last-child {
  border-bottom: none;
}

.line1 {
  display: flex;
  gap: 10px;
  align-items: baseline;
  min-width: 0;
}

.kind {
  color: var(--accent);
  font-size: 12px;
  flex-shrink: 0;
}

.owner {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  min-width: 0;
}

.size {
  color: var(--dim);
  font-size: 12px;
  flex-shrink: 0;
  margin-left: auto;
}

.miss {
  color: var(--err);
  font-size: 12px;
  flex-shrink: 0;
}

.line2 {
  color: var(--dim);
  font-size: 12px;
  word-break: break-all;
  margin-top: 2px;
}

.item.missing .owner {
  color: var(--err);
}

.empty {
  text-align: center;
  color: var(--dim);
  padding: 24px 0;
  font-size: 13px;
}

.results {
  border-top: 1px dashed var(--line);
  padding-top: 8px;
  max-height: 20vh;
  overflow: auto;
}

.rhead {
  color: var(--dim);
  font-size: 12px;
}

.rline {
  display: flex;
  gap: 8px;
  font-size: 12px;
  padding: 2px 0;
}

.rblob {
  color: var(--dim);
  font-family: monospace;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  flex-shrink: 0;
  max-width: 40%;
}

.rline.ready span:last-child {
  color: var(--ok);
}

.rline.size-mismatch span:last-child,
.rline.no-artifact span:last-child {
  color: var(--err);
}

.summary {
  color: var(--dim);
  font-size: 12px;
}

.row {
  display: flex;
  gap: 10px;
  align-items: center;
}

.spacer {
  flex: 1;
}
</style>
