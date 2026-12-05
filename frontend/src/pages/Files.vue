<script setup lang="ts">
// Files.vue — 主浏览页:搜索框(300ms 防抖,文件名/备注/目录名/标签;范围 =
// 当前目录整棵子树,根目录 = 全库,占位符与结果头标注)、工具栏
// (上传文件/文件夹、新建文件夹、下载、视图切换;操作类入口已收进右键菜单,
// 见 TODO-20)、面包屑、列表/网格双视图、右侧详情面板。
// 条目单击 = 右栏详情/元数据,目录双击 = 进入(loadFolder);搜索态与浏览态
// 同构(左结果列表 + 右详情面板):文件命中单击即详情,目录命中单击详情、
// 双击进入(同款 250ms 判定,双击不闪面板)。
import { computed, onUnmounted, ref, watch } from 'vue'
import { index } from '../../wailsjs/go/models'
import {
  store,
  loadFolder,
  searchDebounced,
  exitSearch,
  upload,
  downloadSelected,
  deleteEntries,
  openDetail,
  openSearchFolderDetail,
  askConfirm,
} from '../store'
import FileTable from '../components/FileTable.vue'
import CardGrid from '../components/CardGrid.vue'
import DetailPanel from '../components/DetailPanel.vue'
import MoveDialog from '../components/MoveDialog.vue'
import MetaDialog from '../components/MetaDialog.vue'
import NewFolderDialog from '../components/NewFolderDialog.vue'
import RenameDialog from '../components/RenameDialog.vue'
import OutboxDialog from '../components/OutboxDialog.vue'
import ContextMenu, { type CtxItem } from '../components/ContextMenu.vue'
import { humanSize } from '../format'
import { fileKind, folderKind } from '../fileIcon'
import { Upload } from 'lucide-vue-next'

const query = ref('')
const showMove = ref(false)
const showNewFolder = ref(false)
const showOutbox = ref(false)

// 上传悬浮菜单:移入展开、移出收起(点击可强制切换);条目点击后收起
const uploadMenu = ref(false)

function startUpload(kind: 'files' | 'folder', manual = false) {
  uploadMenu.value = false
  upload(kind, manual)
}

function openOutbox() {
  uploadMenu.value = false
  showOutbox.value = true
}
// 换库(TODO-21):store 侧统一回根目录清缓存,这里只清页面本地的搜索词
watch(
  () => store.driveSwitchSeq,
  () => {
    query.value = ''
  },
)
// 重命名目标(TODO-19 目录,文件同款接入):恰好选中一个条目时可用
const renameTarget = ref<{ kind: 'folder' | 'file'; id: number; name: string } | null>(null)
// 元数据对话框目标:目录(TODO-16)或文件(TODO-17),恰好选中一个时可用
const metaTarget = ref<{ mode: 'folder' | 'file'; id: number; name: string; pack: boolean } | null>(null)

const selTotal = computed(() => store.selection.size + store.folderSelection.size)

// 搜索范围 = 当前目录整棵子树(根目录 = 全库):占位符与结果头都标注,
// 免得"怎么搜不到别的目录里的东西"被当成坏了
const searchScopePath = computed(() => {
  const segs = store.folder.crumbs.slice(1).map((c) => c.Name).filter(Boolean)
  return segs.length ? '/' + segs.join('/') : ''
})

// 选中计数(面包屑栏右侧):零选不占位;文件/目录分侧计数,混选时都给
// ——右键菜单的批量动作(移动/删除)按这个数决定禁用态,常驻可见可对账
const selCountText = computed(() => {
  const f = store.selection.size
  const d = store.folderSelection.size
  if (f && d) return `已选 ${f} 文件、${d} 文件夹`
  if (f) return `已选 ${f} 个文件`
  if (d) return `已选 ${d} 个文件夹`
  return ''
})

function onSearch(q: string) {
  query.value = q
  searchDebounced(q)
}

function openFolder(id: number) {
  exitSearch()
  query.value = ''
  loadFolder(id)
}

// ---- 搜索命中行点击(效果与浏览态直接选中一致:右栏详情 + 行内高亮)----
// 文件命中:单击即详情。目录命中:与 FileTable 同款 250ms 单击判定——
// 双击进入目录前必先落一次 click,直接挂面板会先闪一下再导航。

function isHitSel(kind: 'folder' | 'file', id: number): boolean {
  const s = store.search.selected
  return !!s && s.kind === kind && s.id === id
}

function onFileHit(id: number) {
  store.search.selected = { kind: 'file', id }
  openDetail(id)
}

let hitClickTimer: ReturnType<typeof setTimeout> | null = null

function onFolderHit(f: index.FolderHit) {
  if (hitClickTimer) {
    clearTimeout(hitClickTimer)
    hitClickTimer = null
    return // 双击的第二击:让位 dblclick
  }
  hitClickTimer = setTimeout(() => {
    hitClickTimer = null
    // 判定窗口内已退出搜索(清空输入/换库):面板语义已回归浏览列表,静默放弃
    if (!store.search.active) return
    store.search.selected = { kind: 'folder', id: f.ID }
    openSearchFolderDetail(f)
  }, 250)
}

function onFolderHitDbl(id: number) {
  if (hitClickTimer) {
    clearTimeout(hitClickTimer)
    hitClickTimer = null
  }
  openFolder(id)
}

// 页面卸载时撤掉挂起的单击判定,免得定时器在搜索态外落地
onUnmounted(() => {
  if (hitClickTimer) clearTimeout(hitClickTimer)
})

async function onDelete() {
  const n = selTotal.value
  if (n === 0) return
  const extra = store.folderSelection.size > 0 ? '\n注意:目录只从列表隐藏,其内文件需逐个删除后由「孤儿清理」回收远端空间。' : ''
  if (
    !(await askConfirm({
      title: '删除条目',
      message: `删除 ${n} 个条目?${extra}`,
      danger: true,
      confirmText: '删除',
    }))
  )
    return
  await deleteEntries()
}

function onRename() {
  // 目录与文件各取唯一选中:右键菜单/快捷路径都保证这里至多一个命中
  const fid = [...store.folderSelection][0]
  if (fid) {
    renameTarget.value = { kind: 'folder', id: fid, name: store.folder.entries.find((e) => e.ID === fid)?.Name ?? '' }
    return
  }
  const id = [...store.selection][0]
  const e = store.folder.entries.find((x) => x.ID === id)
  if (e) renameTarget.value = { kind: 'file', id, name: e.Name }
}

function onMeta() {
  const fid = [...store.folderSelection][0]
  if (fid) {
    metaTarget.value = {
      mode: 'folder',
      id: fid,
      name: store.folder.entries.find((e) => e.ID === fid)?.Name ?? '',
      pack: false,
    }
    return
  }
  const id = [...store.selection][0]
  const e = store.folder.entries.find((x) => x.ID === id)
  if (e) metaTarget.value = { mode: 'file', id, name: e.Name, pack: e.Pack }
}

// ---- 右键菜单(TODO-20):右键即选(目标不在选区时变为唯一选中,已在
// 选区则保持多选,配合勾选框可先多选再右键批量操作),条目按选区算禁用态;
// 四个动作与被移除的工具栏按钮同函数,行为逐项一致。
const ctxPos = ref<{ x: number; y: number } | null>(null)

function onEntryMenu(e: MouseEvent, entry: index.Entry) {
  const sel = entry.IsFolder ? store.folderSelection : store.selection
  if (!sel.has(entry.ID)) {
    store.selection.clear()
    store.folderSelection.clear()
    sel.add(entry.ID)
  }
  ctxPos.value = { x: e.clientX, y: e.clientY }
}

const ctxItems = computed<CtxItem[]>(() => {
  const nFiles = store.selection.size
  const nFolders = store.folderSelection.size
  const single = nFiles + nFolders === 1
  return [
    {
      label: '重命名',
      disabled: !single,
      title: single ? '' : '恰好选中一个条目时可用',
      action: onRename,
    },
    {
      label: '移动',
      // MoveEntries 文件与目录同收(目录移动零流量,改挂点即可);
      // 移进自身子树/祖先-后代同移由索引层拒绝,经 toast 报错
      disabled: nFiles + nFolders === 0,
      title: nFiles + nFolders === 0 ? '先选中要移动的条目' : '',
      action: () => (showMove.value = true),
    },
    {
      label: '元数据',
      disabled: !single,
      title: single ? '' : '恰好选中一个条目时可用',
      action: onMeta,
    },
    {
      label: single ? '删除' : `删除 ${nFiles + nFolders} 项`,
      disabled: nFiles + nFolders === 0,
      danger: true,
      action: onDelete,
    },
  ]
})
</script>

<template>
  <div class="files">
    <!-- 工具栏 -->
    <div class="toolbar">
      <input
        class="search"
        type="text"
        :placeholder="searchScopePath ? `在 ${searchScopePath} 内搜索…` : '全库搜索:文件名 / 备注 / 目录 / 标签…'"
        :value="query"
        @input="onSearch(($event.target as HTMLInputElement).value)"
      />
      <span class="spacer" />
      <!-- 上传悬浮菜单:直接上传 / 手动上传(423 网盘:只加密记账,产物手工
           搬运后经出站箱检查收账)/ 出站箱入口,收拢原两个上传按钮 -->
      <div class="upload-menu" @mouseleave="uploadMenu = false">
        <button class="upload-toggle" @mouseenter="uploadMenu = true" @click="uploadMenu = !uploadMenu">
          <Upload :size="14" />
          上传
          <span class="caret">▾</span>
        </button>
        <div v-if="uploadMenu" class="menu">
          <button @click="startUpload('files')">上传文件</button>
          <button @click="startUpload('folder')">上传文件夹</button>
          <div class="menu-sep" />
          <button @click="startUpload('files', true)" title="只加密+记账不发 PUT:产物落本地出站箱,手工搬运后经出站箱检查收账">手动上传:文件</button>
          <button @click="startUpload('folder', true)" title="只加密+记账不发 PUT:产物落本地出站箱,手工搬运后经出站箱检查收账">手动上传:文件夹</button>
          <div class="menu-sep" />
          <button @click="openOutbox">出站箱…</button>
        </div>
      </div>
      <button @click="showNewFolder = true">新建文件夹</button>
      <button :disabled="selTotal === 0" title="文件与目录皆可;目录按虚拟结构整棵还原" @click="downloadSelected">下载</button>
      <button class="view" :title="store.view === 'grid' ? '切到列表' : '切到网格'" @click="store.view = store.view === 'grid' ? 'list' : 'grid'">
        {{ store.view === 'grid' ? '☰' : '▦' }}
      </button>
    </div>

    <!-- 搜索结果态:左结果列表 + 右详情面板,与浏览态 .body 同构 -->
    <div v-if="store.search.active" class="body">
      <div class="search-results">
        <div class="search-head">
          <span>“{{ store.search.query }}”{{ searchScopePath ? ` 在 ${searchScopePath} 内` : '' }} 的结果:{{ store.search.folders.length }} 个目录 · {{ store.search.files.length }} 个文件</span>
          <button @click="((query = ''), exitSearch())">退出搜索</button>
        </div>
        <div class="search-list">
          <div
            v-for="f in store.search.folders"
            :key="'f' + f.ID"
            class="hit folder"
            :class="{ sel: isHitSel('folder', f.ID) }"
            title="单击查看详情,双击进入目录"
            @click="onFolderHit(f)"
            @dblclick="onFolderHitDbl(f.ID)"
          >
            <span class="kind"><component :is="folderKind.icon" :size="15" :color="folderKind.color" /></span>
            <span class="name">{{ f.Name }}</span>
            <span class="dim">{{ f.Path }}</span>
            <span v-if="f.Note" class="dim note">{{ f.Note }}</span>
            <span v-for="t in f.Tags" :key="t" class="tag">#{{ t }}</span>
          </div>
          <div
            v-for="h in store.search.files"
            :key="h.ID"
            class="hit"
            :class="{ sel: isHitSel('file', h.ID) }"
            @click="onFileHit(h.ID)"
          >
            <span class="kind"><component :is="fileKind(h.Name).icon" :size="15" :color="fileKind(h.Name).color" /></span>
            <span class="name">{{ h.Name }}</span>
            <span class="dim">{{ h.Path }}</span>
            <span class="dim size">{{ humanSize(h.Size) }}</span>
            <span v-if="h.Note" class="dim note">{{ h.Note }}</span>
            <span v-for="t in h.Tags" :key="t" class="tag">#{{ t }}</span>
          </div>
          <div v-if="store.search.folders.length === 0 && store.search.files.length === 0" class="no-hit">没有命中</div>
        </div>
      </div>
      <DetailPanel />
    </div>

    <!-- 正常浏览态 -->
    <template v-else>
      <div class="breadcrumb">
        <template v-for="(c, i) in store.folder.crumbs" :key="c.ID">
          <span class="crumb" :class="{ last: i === store.folder.crumbs.length - 1 }" @click="loadFolder(c.ID)">
            {{ c.Name || '根' }}
          </span>
          <span v-if="i < store.folder.crumbs.length - 1" class="sep">/</span>
        </template>
        <span v-if="selCountText" class="sel-count">{{ selCountText }}</span>
      </div>
      <div class="body">
        <div class="list-wrap">
          <FileTable v-if="store.view === 'list'" @open="openFolder" @menu="onEntryMenu" />
          <CardGrid v-else @open="openFolder" @menu="onEntryMenu" />
        </div>
        <DetailPanel />
      </div>
    </template>

    <MoveDialog v-if="showMove" @close="showMove = false" />
    <NewFolderDialog v-if="showNewFolder" @close="showNewFolder = false" />
    <OutboxDialog v-if="showOutbox" @close="showOutbox = false" />
    <RenameDialog
      v-if="renameTarget"
      :kind="renameTarget.kind"
      :id="renameTarget.id"
      :current-name="renameTarget.name"
      @close="renameTarget = null"
    />
    <MetaDialog
      v-if="metaTarget"
      :mode="metaTarget.mode"
      :id="metaTarget.id"
      :name="metaTarget.name"
      :pack="metaTarget.pack"
      @close="metaTarget = null"
    />
    <ContextMenu v-if="ctxPos" :x="ctxPos.x" :y="ctxPos.y" :items="ctxItems" @close="ctxPos = null" />
  </div>
</template>

<style scoped>
.files {
  height: 100%;
  display: flex;
  flex-direction: column;
}

.toolbar {
  display: flex;
  gap: 8px;
  padding: 10px 12px;
  align-items: center;
  border-bottom: 1px solid var(--line);
  flex-wrap: wrap;
}

.search {
  width: 260px;
}

.spacer {
  flex: 1;
}

.view {
  width: 40px;
  padding: 7px 0;
}

/* 上传悬浮菜单:按钮相对定位,面板绝对悬挂其下(悬浮展开,移出收起) */
.upload-menu {
  position: relative;
  display: inline-block;
}

.upload-toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.caret {
  font-size: 10px;
  opacity: 0.7;
}

.menu {
  position: absolute;
  top: calc(100% + 6px);
  left: 0;
  z-index: 30;
  min-width: 150px;
  padding: 4px 0;
  background: var(--panel);
  border: 1px solid var(--line);
  border-radius: 8px;
  box-shadow: 0 6px 16px rgba(0, 0, 0, 0.25);
  display: flex;
  flex-direction: column;
}

/* 菜单条目:覆写全局 button 样式,左对齐全宽命中区 */
.menu button {
  text-align: left;
  padding: 8px 16px;
  background: none;
  border: none;
  border-radius: 0;
  font: inherit;
  color: var(--text);
  cursor: pointer;
  white-space: nowrap;
  width: 100%;
}

.menu button:hover {
  background: var(--panel-2);
  color: var(--accent);
}

.menu-sep {
  height: 1px;
  background: var(--line);
  margin: 4px 0;
}

.breadcrumb {
  padding: 8px 12px;
  color: var(--dim);
  font-size: 13px;
  border-bottom: 1px solid var(--line);
  display: flex;
  gap: 4px;
  flex-wrap: wrap;
}

.crumb {
  cursor: pointer;
}

.crumb:hover {
  color: var(--accent);
}

.crumb.last {
  color: var(--text);
  cursor: default;
}

.sep {
  opacity: 0.5;
}

/* 选中计数:margin-left:auto 推到行尾,出现/消失不挪动左侧面包屑 */
.sel-count {
  margin-left: auto;
  color: var(--accent);
  font-size: 12px;
  white-space: nowrap;
}

.body {
  flex: 1;
  display: flex;
  min-height: 0;
}

.list-wrap {
  flex: 1;
  overflow: auto;
  min-width: 0;
}

/* 搜索结果:与 .list-wrap 同为 .body 行布局的可滚动左栏 */
.search-results {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.search-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  padding: 8px 12px;
  color: var(--dim);
  border-bottom: 1px solid var(--line);
}

.search-list {
  flex: 1;
  overflow: auto;
  padding: 4px 0;
}

.hit {
  display: flex;
  gap: 10px;
  align-items: baseline;
  padding: 6px 14px;
  cursor: pointer;
  font-size: 13px;
}

.hit:hover {
  background: var(--panel);
}

/* 命中行选中态:与列表视图 tr.sel 同款底色(置后,选中+悬停时保持选中色) */
.hit.sel {
  background: rgba(79, 140, 255, 0.12);
}

/* 类型图标列:SVG 与文字基线对齐会偏低,固定列宽 + 居中更稳 */
.kind {
  flex: 0 0 18px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  align-self: center;
}

.hit.folder .name {
  color: var(--accent);
}

.name {
  white-space: nowrap;
}

.dim {
  color: var(--dim);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.note {
  max-width: 260px;
}

.size {
  flex-shrink: 0;
}

.tag {
  color: var(--accent);
  font-size: 12px;
}

.no-hit {
  text-align: center;
  color: var(--dim);
  padding: 40px 0;
}
</style>
