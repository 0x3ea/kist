package main

// app_outbox.go — 出站箱的 GUI 绑定(TODO-13 机制补上图形入口):弱网/大
// 文件场景(部分网盘 WebDAV 传大文件恒 423 Locked)把「加密+记账」与「上传」
// 拆开——手动上传 = DeferUploadPaths 只加密记账、产物落本地 outbox/;用户
// 用网盘官方客户端把产物原样搬到 OutboxItem.DestPath 指示的位置;搬完
// OutboxVerify 经 WebDAV PROPFIND 逐笔收账(远端已有且大小相符 → 转
// ready、删本地产物)。push(择机重传)与 discard(放弃一笔)仍走 CLI,
// GUI 覆盖手动搬运闭环即可。

import (
	"log/slog"
	"os"
	"os/exec"
	"path"
	"runtime"

	"kist/internal/config"
	"kist/internal/errs"
	"kist/internal/index"
	"kist/internal/remote"
	"kist/internal/transfer"
)

// artifactPathOf 出站箱产物路径(按侧别):source/ 放文件产物,covers/ 放
// 封面产物——与远端命名空间同构,本地目录即搬运指引。
func artifactPathOf(blob string, isCover bool) string {
	if isCover {
		return transfer.OutboxCoverPath(blob)
	}
	return transfer.OutboxSourcePath(blob)
}

// OutboxItem 出站箱一笔挂账的 GUI 投影:手工搬运需要知道产物搬到哪、对应
// 哪个文件——索引里只有随机 blob 名,映射关系在这里摊平。
type OutboxItem struct {
	Blob     string // 产物文件名(= 远端对象名,搬运时保持原样,别改名)
	Size     int64  // 密文大小(远端核对的口径)
	Kind     string // file | cover | folder-cover(后两者走 covers/ 子命名空间)
	Owner    string // 属主可读名:文件虚拟路径 / 封面:路径 / 目录封面:目录名
	DestPath string // 远端目标路径提示(网盘里看到的位置,含 RootPath)
	Missing  bool   // 本地产物缺失(索引有账、outbox/ 里文件不在)
}

// DeferUploadPaths 手动上传入队:与 UploadPaths 同构,但止于「加密+记账+
// 产物入出站箱」不发 PUT——运输交给用户手工搬运(423 网盘)或择机 CLI
// outbox push。搬运完成后 OutboxVerify 收账。进度照走 transfer:update,
// 传输页可见「已入出站箱」终态。
func (a *App) DeferUploadPaths(paths []string, destFolderID int64) (n int, err error) {
	defer a.panicGuard(&err)
	if len(paths) == 0 {
		return 0, a.wrap(errs.New(errs.BadConfig, "未选择任何文件"))
	}
	if err := a.requireUnlocked(); err != nil {
		return 0, a.wrap(err)
	}
	mgr, err := a.requireMgr()
	if err != nil {
		return 0, a.wrap(err)
	}
	if destFolderID <= 0 {
		destFolderID = 1
	}
	n, err = mgr.DeferPaths(a.callCtx(), paths, destFolderID)
	if err != nil {
		return n, a.wrap(err)
	}
	return n, nil
}

// OutboxList 出站箱挂账清单:文件 ∪ 封面(文件侧 TODO-10,目录侧 v6)——
// 封面与属主同进退,不列会变成"看不见的待上传"。纯索引读,不需解锁。
func (a *App) OutboxList() (items []OutboxItem, err error) {
	defer a.panicGuard(&err)
	db, err := a.requireDB()
	if err != nil {
		return items, a.wrap(err)
	}
	root := a.activeRootPath()
	items = []OutboxItem{}
	appendItem := func(blob string, size int64, kind, owner string, isCover bool) {
		dest := path.Join(root, blob)
		if isCover {
			dest = path.Join(root, remote.CoversDir, blob)
		}
		_, serr := os.Stat(artifactPathOf(blob, isCover))
		items = append(items, OutboxItem{
			Blob: blob, Size: size, Kind: kind, Owner: owner, DestPath: dest,
			Missing: serr != nil,
		})
	}

	files, err := db.ListUploading()
	if err != nil {
		return items, a.wrap(errs.From(err))
	}
	for _, f := range files {
		appendItem(f.BlobName, f.CipherSize, "file", a.filePathOf(db, f), false)
	}
	covers, err := db.ListUploadingCovers()
	if err != nil {
		return items, a.wrap(errs.From(err))
	}
	for _, c := range covers {
		owner := c.BlobName
		if row, gerr := db.GetFile(c.FileID); gerr == nil {
			owner = "封面:" + a.filePathOf(db, row)
		}
		appendItem(c.BlobName, c.Size, "cover", owner, true)
	}
	folderCovers, err := db.ListUploadingFolderCovers()
	if err != nil {
		return items, a.wrap(errs.From(err))
	}
	for _, c := range folderCovers {
		owner := c.BlobName
		if f, gerr := db.GetFolder(c.FolderID); gerr == nil {
			owner = "目录封面:" + f.Name
		}
		appendItem(c.BlobName, c.Size, "folder-cover", owner, true)
	}
	return items, nil
}

// OutboxVerify 手工搬运后收账:PROPFIND 逐笔核对(O(1),万级也廉价)——
// 远端已有且大小相符 → 转 ready 并删本地产物;缺失/大小不符如实报告。
// 收账动了索引,发 index:changed 让浏览列表即时刷新(待上传 → 已上传)。
func (a *App) OutboxVerify() (rs []transfer.VerifyResult, err error) {
	defer a.panicGuard(&err)
	db, err := a.requireDB()
	if err != nil {
		return rs, a.wrap(err)
	}
	store, err := a.requireStore()
	if err != nil {
		return rs, a.wrap(err)
	}
	rs, err = transfer.RunOutboxVerify(a.callCtx(), store, db)
	if err != nil {
		return rs, a.wrap(errs.From(err))
	}
	if rs == nil {
		rs = []transfer.VerifyResult{} // 空结果归一为数组(JSON null 防御)
	}
	a.emitIndexChanged("outbox-verify")
	return rs, nil
}

// OpenOutboxDir 在系统文件管理器里打开出站箱目录(拖拽搬运的起点),返回
// 路径供提示——环境打不开文件管理器时用户仍可按路径手动导航。
// 不走 wails BrowserOpenURL:它的 URL 校验只放行 http(s),file:// 被直接
// 拒绝(实测日志 "Invalid URL scheme not allowed")——直接 exec 平台句柄,
// 路径原样走 argv,不经 URL 编码,空格与中文都安全。
func (a *App) OpenOutboxDir() (dir string, err error) {
	defer a.panicGuard(&err)
	dir = config.OutboxDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return dir, a.wrap(errs.From(err))
	}
	if a.ctx == nil {
		return dir, nil // 测试环境(ctx 未注入)只保证目录就绪,不真开窗口
	}
	if oerr := openInFileManager(dir); oerr != nil {
		slog.Warn("唤起文件管理器失败,请按提示路径手动导航", "dir", dir, "err", oerr)
	}
	return dir, nil
}

// openInFileManager 平台句柄打开目录:Linux xdg-open / Windows explorer /
// macOS open。Start 不等待——文件管理器的生命周期与 kist 无关;唤起失败
// 不是错误(路径已在 toast 里),记日志即可。
func openInFileManager(dir string) error {
	var name string
	switch runtime.GOOS {
	case "windows":
		name = "explorer.exe"
	case "darwin":
		name = "open"
	default:
		name = "xdg-open"
	}
	return exec.Command(name, dir).Start()
}

// activeRootPath 活动盘的远端根目录(出站箱 DestPath 提示用);未配置回落
// 默认 /kist,与 CLI cfgRootPath 同口径。
func (a *App) activeRootPath() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg != nil {
		if d := a.cfg.ActiveDrive(); d != nil && d.RootPath != "" {
			return d.RootPath
		}
	}
	return "/kist"
}

// filePathOf 文件行的完整虚拟路径(出站箱清单的属主名);路径查失败回落
// 文件名——清单可用性优先,不为边角失败整单报错。
func (a *App) filePathOf(db *index.DB, f index.FileRow) string {
	if crumbs, err := db.FolderPath(f.FolderID); err == nil {
		return virtualPath(crumbs, f.Name)
	}
	return f.Name
}
