package main

// 出站箱 GUI 绑定测试:手动上传闭环(defer → 清单 → 手工搬运 → verify
// 收账)。走 newNetworkedApp 真管线:defer 加密真实发生,图片文件的缩略图
// 封面随之同 defer(e2e 同款同进退语义);「手工搬运」用 MKCOL+PUT 直接对
// httptest WebDAV 落字节,等价网盘官方客户端/网页上传。

import (
	"bytes"
	"net/http"
	"os"
	"path"
	"strings"
	"testing"
	"time"

	"kist/internal/transfer"
)

// waitOutboxIdle 等传输管线跑完(defer 任务到「已入出站箱」终态)。
func waitOutboxIdle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if a.mgr.Idle() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("等待传输管线空闲超时")
}

// davMkdirs 逐级 MKCOL(已存在的 405 忽略),模拟网盘客户端自动建目录。
func davMkdirs(t *testing.T, srvURL, dir string) {
	t.Helper()
	cur := ""
	for _, s := range strings.Split(strings.Trim(dir, "/"), "/") {
		cur += "/" + s
		req, _ := http.NewRequest("MKCOL", srvURL+cur, nil)
		req.SetBasicAuth("u", "p")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("MKCOL %s: %v", cur, err)
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("MKCOL %s: %d", cur, resp.StatusCode)
		}
	}
}

// davPutRaw PUT 字节(手工搬运本体:文件名保持原样落到目标路径)。
func davPutRaw(t *testing.T, srvURL, dest string, body []byte) {
	t.Helper()
	req, err := http.NewRequest("PUT", srvURL+dest, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("u", "p")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT %s: %v", dest, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("PUT %s: %d", dest, resp.StatusCode)
	}
}

func outboxFind(items []OutboxItem, kind string) *OutboxItem {
	for i := range items {
		if items[i].Kind == kind {
			return &items[i]
		}
	}
	return nil
}

// TestOutboxManualFlow 手动上传闭环:图片 defer(文件+封面两笔挂账)→ 清单
// 带正确目标路径 → 未搬运 verify 报 missing → 模拟搬运 → verify 收账转
// ready、删本地产物、清单清空。
func TestOutboxManualFlow(t *testing.T) {
	a, srv := newNetworkedApp(t)
	folder := seedFolder(t, a.db, "手动上传")

	src := makeCoverJPEG(t, t.TempDir()) // 图片文件:defer 连缩略图封面一起挂账
	n, err := a.DeferUploadPaths([]string{src}, folder)
	if err != nil || n != 1 {
		t.Fatalf("DeferUploadPaths: n=%d err=%v", n, err)
	}
	waitOutboxIdle(t, a)

	items, err := a.OutboxList()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("图片 defer 应挂账两笔(文件+封面):%+v", items)
	}
	fi := outboxFind(items, "file")
	ci := outboxFind(items, "cover")
	if fi == nil || ci == nil {
		t.Fatalf("应有 file 与 cover 两类挂账:%+v", items)
	}
	if fi.DestPath != "/kist/"+fi.Blob || fi.Missing {
		t.Fatalf("文件目标路径/产物状态不符:%+v", fi)
	}
	if ci.DestPath != "/kist/covers/"+ci.Blob || ci.Missing {
		t.Fatalf("封面目标路径/产物状态不符:%+v", ci)
	}
	if !strings.Contains(ci.Owner, "封面:") {
		t.Fatalf("封面属主应为可读名:%+v", ci)
	}
	// 双子目录布局:文件产物在 source/,封面产物在 covers/(与远端命名空间
	// 同构,目录即搬运指引)
	if _, serr := os.Stat(transfer.OutboxSourcePath(fi.Blob)); serr != nil {
		t.Fatalf("文件产物应在 source/ 子目录:%v", serr)
	}
	if _, serr := os.Stat(transfer.OutboxCoverPath(ci.Blob)); serr != nil {
		t.Fatalf("封面产物应在 covers/ 子目录:%v", serr)
	}

	// 未搬运先检查:全部 missing,账不动
	rs, err := a.OutboxVerify()
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 {
		t.Fatalf("verify 应报两笔:%+v", rs)
	}
	for _, r := range rs {
		if r.Action != "missing" {
			t.Fatalf("未搬运应 missing:%+v", r)
		}
	}
	if items, _ = a.OutboxList(); len(items) != 2 {
		t.Fatalf("missing 不应收账:%+v", items)
	}

	// 手工搬运:产物字节按 DestPath 原样 PUT(父目录逐级建)
	for _, it := range items {
		davMkdirs(t, srv.URL, path.Dir(it.DestPath))
		art, err := os.ReadFile(transfer.OutboxSourcePath(it.Blob))
		if it.Kind != "file" {
			art, err = os.ReadFile(transfer.OutboxCoverPath(it.Blob))
		}
		if err != nil {
			t.Fatal(err)
		}
		davPutRaw(t, srv.URL, it.DestPath, art)
	}

	// 再检查:收账转 ready、本地产物删除、清单清空
	rs, err = a.OutboxVerify()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Action != "ready" {
			t.Fatalf("搬运后应收账 ready:%+v", r)
		}
	}
	if files, _ := a.db.ListUploading(); len(files) != 0 {
		t.Fatalf("文件账应收账清空:%+v", files)
	}
	if covers, _ := a.db.ListUploadingCovers(); len(covers) != 0 {
		t.Fatalf("封面账应收账清空:%+v", covers)
	}
	if items, _ = a.OutboxList(); len(items) != 0 {
		t.Fatalf("收账后清单应清空:%+v", items)
	}
}

// TestOutboxNoArtifact 索引有账、产物缺失:清单标 Missing,verify 报
// no-artifact 不误收账。
func TestOutboxNoArtifact(t *testing.T) {
	a, _ := newNetworkedApp(t)
	folder := seedFolder(t, a.db, "合集")
	src := makeBinSource(t) // .bin 无缩略图,恰好一笔挂账
	n, err := a.DeferUploadPaths([]string{src}, folder)
	if err != nil || n != 1 {
		t.Fatalf("DeferUploadPaths: n=%d err=%v", n, err)
	}
	waitOutboxIdle(t, a)

	items, err := a.OutboxList()
	if err != nil || len(items) != 1 {
		t.Fatalf("应恰一笔挂账:%+v %v", items, err)
	}
	if err := os.Remove(transfer.OutboxSourcePath(items[0].Blob)); err != nil {
		t.Fatal(err)
	}
	items, err = a.OutboxList()
	if err != nil || len(items) != 1 || !items[0].Missing {
		t.Fatalf("产物缺失应标 Missing:%+v %v", items, err)
	}

	rs, err := a.OutboxVerify()
	if err != nil || len(rs) != 1 || rs[0].Action != "no-artifact" {
		t.Fatalf("产物缺失应报 no-artifact:%+v %v", rs, err)
	}
	if files, _ := a.db.ListUploading(); len(files) != 1 {
		t.Fatalf("no-artifact 不应收账:%+v", files)
	}
}

// TestOutboxGuards 未选择路径 BAD_CONFIG;未启动的 App 上 verify 必须报错
// (requireDB 先行,裸 App 报 INTERNAL 索引库不可用——同为终态拒绝)。
func TestOutboxGuards(t *testing.T) {
	a := NewApp()
	if _, err := a.DeferUploadPaths(nil, 1); err == nil || !strings.HasPrefix(err.Error(), "[BAD_CONFIG]") {
		t.Fatalf("空路径应 BAD_CONFIG:%v", err)
	}
	if _, err := a.OutboxVerify(); err == nil {
		t.Fatal("未启动的 App 上 verify 应报错")
	}
	// OpenOutboxDir 不依赖网络/解锁:建目录并返回路径(ctx 未注入则不打开)
	dir, err := a.OpenOutboxDir()
	if err != nil || dir == "" {
		t.Fatalf("OpenOutboxDir: %q %v", dir, err)
	}
	if st, serr := os.Stat(dir); serr != nil || !st.IsDir() {
		t.Fatalf("出站箱目录应已创建:%s %v", dir, serr)
	}
}

// makeBinSource 造一个 .bin 源文件(无缩略图路径)。
func makeBinSource(t *testing.T) string {
	t.Helper()
	p := path.Join(t.TempDir(), "数据.bin")
	if err := os.WriteFile(p, []byte("payload"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
