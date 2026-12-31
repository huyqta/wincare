//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"wincare/core"
)

const version = "1.5.2"

//go:embed ui
var uiFS embed.FS

// ---------- Phân tích ổ đĩa chạy nền ----------

var job struct {
	sync.Mutex
	path    string
	cancel  context.CancelFunc
	prog    *core.Progress
	result  *core.Analysis
	err     string
	running bool
}

func startAnalyze(path string) error {
	path = filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return errors.New(`Nhập đường dẫn đầy đủ, ví dụ C:\Users`)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return errors.New("Không mở được thư mục này")
	}
	job.Lock()
	defer job.Unlock()
	if job.cancel != nil {
		job.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &core.Progress{}
	job.path, job.cancel, job.prog, job.result, job.err, job.running = path, cancel, p, nil, "", true
	go func() {
		defer guard("quét dung lượng")
		defer cancel()
		a, err := core.Analyze(ctx, path, 100, p)
		job.Lock()
		defer job.Unlock()
		if job.prog != p {
			return // đã có lượt quét mới hơn
		}
		job.running, job.result = false, a
		if errors.Is(err, context.Canceled) {
			job.err = "Đã dừng quét"
		} else if err != nil {
			job.err = "Không đọc được thư mục này"
		}
	}()
	return nil
}

func analyzeState() map[string]any {
	job.Lock()
	defer job.Unlock()
	m := map[string]any{"running": job.running, "path": job.path, "error": job.err, "ready": job.result != nil}
	if job.prog != nil {
		m["files"], m["bytes"] = job.prog.Files.Load(), job.prog.Bytes.Load()
	}
	return m
}

// ---------- Tìm file trùng lặp chạy nền ----------

var dup struct {
	sync.Mutex
	cancel  context.CancelFunc
	prog    *core.DupProgress
	groups  []core.DupGroup
	path    string
	err     string
	running bool
}

func dupGroups() []core.DupGroup {
	dup.Lock()
	defer dup.Unlock()
	return dup.groups
}

func startDupes(path string, least int64) error {
	path = filepath.Clean(strings.TrimSpace(path))
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() || !filepath.IsAbs(path) || strings.HasPrefix(path, `\\`) {
		return errors.New(`Nhập đường dẫn đầy đủ, ví dụ C:\Users`)
	}
	for _, d := range drives() {
		if d.Cloud && inside(path+`\x`, d.Path) {
			return errors.New("Ổ này chứa file trên mây. So nội dung sẽ phải tải toàn bộ về máy nên WinCare không quét")
		}
	}
	dup.Lock()
	defer dup.Unlock()
	if dup.cancel != nil {
		dup.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &core.DupProgress{}
	dup.path, dup.cancel, dup.prog, dup.groups, dup.err, dup.running = path, cancel, p, nil, "", true
	prot, deny := protectedDirs(), forbiddenDirs()
	// Bỏ qua nơi không cho xóa: Windows, Program Files, thùng rác...
	skip := func(d string) bool {
		return len(d) > 3 && core.Deletable(d+`\x`, prot, deny) != nil
	}
	go func() {
		defer guard("tìm file trùng")
		defer cancel()
		g, err := core.FindDupes(ctx, path, max(least, 1), skip, p)
		dup.Lock()
		defer dup.Unlock()
		if dup.prog != p {
			return
		}
		dup.running, dup.groups = false, g
		if errors.Is(err, context.Canceled) {
			dup.err = "Đã dừng tìm"
		} else if err != nil {
			dup.err = "Không đọc được thư mục này"
		}
	}()
	return nil
}

func dupState() any {
	dup.Lock()
	defer dup.Unlock()
	m := map[string]any{"running": dup.running, "path": dup.path, "error": dup.err, "ready": dup.groups != nil}
	if dup.prog != nil {
		m["found"], m["todo"], m["done"] = dup.prog.Found.Load(), dup.prog.Todo.Load(), dup.prog.Done.Load()
	}
	if g := dup.groups; g != nil {
		var waste int64
		for _, x := range g {
			waste += x.Waste()
		}
		m["count"], m["waste"], m["groups"] = len(g), waste, g[:min(len(g), 300)]
	}
	return m
}

// treeView trả phần cây quanh một thư mục, lấy từ kết quả đã quét trong RAM.
func treeView(path string) (any, error) {
	job.Lock()
	a := job.result
	job.Unlock()
	if a == nil {
		return nil, errors.New("Chưa quét ổ đĩa nào")
	}
	if path == "" {
		path = a.Path
	}
	v := a.View(path, 5)
	if v == nil {
		return nil, errors.New("Thư mục này không có trong lần quét vừa rồi")
	}
	return map[string]any{"root": a.Path, "view": v, "largest": a.Largest, "errors": a.Errors, "millis": a.Millis}, nil
}

// ---------- Công cụ Windows ----------

type tool struct{ name, line, effect string }

// Chỉ gồm lệnh chỉ đọc, hoặc lệnh có tác động nói trước được. Các lệnh sửa như
// "sfc /scannow" bị loại vì Windows tự quyết file nào bị thay trong lúc chạy,
// không thể đưa danh sách ra duyệt trước.
var tools = map[string]tool{
	"optimize": {"Tối ưu ổ đĩa", `defrag {d}: /O /U /V`, "Sắp xếp lại vị trí dữ liệu (HDD) hoặc báo vùng trống cho ổ (SSD). Không xóa hay sửa nội dung file nào."},
	"chkdsk":   {"Kiểm tra lỗi ổ đĩa", `chkdsk {d}:`, "Chế độ chỉ đọc, không sửa gì."},
	"sfc":      {"Kiểm tra file hệ thống", `sfc /verifyonly`, "Chỉ kiểm tra, không sửa. File hỏng được ghi trong Windows\\Logs\\CBS\\CBS.log."},
	"dism":     {"Kiểm tra kho thành phần Windows", `dism /Online /Cleanup-Image /ScanHealth`, "Chỉ kiểm tra, không sửa."},
	"compact":  {"Xem dung lượng bản cập nhật cũ", `dism /Online /Cleanup-Image /AnalyzeComponentStore`, "Chỉ phân tích, không xóa."},
	"dns":      {"Xóa bộ đệm DNS", `ipconfig /flushdns`, "Xóa danh sách tên miền đang nhớ trong RAM. Không đụng tới file nào."},
	"restore":  {"Tạo điểm khôi phục", `powershell -NoProfile -Command "Checkpoint-Computer -Description 'WinCare' -RestorePointType MODIFY_SETTINGS; Get-ComputerRestorePoint | Select-Object -Last 3 | Format-Table"`, "Tạo thêm một điểm khôi phục. Nếu vùng dành cho khôi phục đã đầy, Windows tự bỏ điểm cũ nhất."},
}

var opens = map[string]string{
	"storage": "ms-settings:storagesense", "apps": "ms-settings:appsfeatures", "update": "ms-settings:windowsupdate",
	"startup": "ms-settings:startupapps", "security": "windowsdefender:", "devices": filepath.Join(sysDir, "devmgmt.msc"),
	"logs": logDir(), "wifi": "ms-settings:network-wifi", "bluetooth": "ms-settings:bluetooth", "lights": "ms-settings:personalization-lighting", "display": "ms-settings:display",
	"memtest": filepath.Join(sysDir, "mdsched.exe"), "lhm": "https://github.com/LibreHardwareMonitor/LibreHardwareMonitor/releases",
	"taskmgr": filepath.Join(sysDir, "taskmgr.exe"),
}

func openSettings(id string) error {
	if u, ok := opens[id]; ok {
		return shellRun("open", u, "")
	}
	return errors.New("Mục không tồn tại")
}

func planTool(id, drv string) ([]action, error) {
	t, ok := tools[id]
	if !ok {
		return nil, errors.New("Công cụ không tồn tại")
	}
	line := t.line
	if strings.Contains(line, "{d}") {
		// {d} chỉ được thay bằng chữ cái của một ổ đĩa có thật.
		if !slices.ContainsFunc(drives(), func(d drive) bool { return d.Path == drv }) {
			return nil, errors.New("Chọn ổ đĩa trước")
		}
		line = strings.ReplaceAll(line, "{d}", drv[:1])
	}
	return []action{{Title: t.name, Where: line, Note: t.effect, run: func() error {
		err := shellRun("runas", filepath.Join(sysDir, "cmd.exe"), "/k title WinCare & "+line)
		if errors.Is(err, syscall.Errno(1223)) {
			return errors.New("Bạn đã từ chối cấp quyền nên lệnh chưa chạy")
		}
		return err
	}}}, nil
}

func openPath(p string) error {
	if _, err := os.Lstat(p); err != nil || !filepath.IsAbs(p) {
		return errors.New("File không còn ở đó")
	}
	cmd := exec.Command(filepath.Join(winDir, "explorer.exe"))
	// explorer có cách tách tham số riêng nên phải tự ghép dòng lệnh.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + p + `"`}
	return cmd.Start()
}

// ---------- HTTP ----------

type req struct {
	ID    string `json:"id"`
	Path  string `json:"path"`
	Drive string `json:"drive"`
	Start string `json:"start"`
	On    bool   `json:"on"`
	Stop  bool   `json:"stop"`

	Kind    string   `json:"kind"`
	IDs     []string `json:"ids"`
	Plan    string   `json:"plan"`
	Exclude []string `json:"exclude"`
	Group   int      `json:"group"`
	Offset  int      `json:"offset"`
	Limit   int      `json:"limit"`
	Query   string   `json:"query"`
	Recycle bool     `json:"recycle"`
	Least   int64    `json:"least"`
}

type handler func(*http.Request, req) (any, error)

func act(f func(req) error) handler {
	return func(_ *http.Request, q req) (any, error) { return map[string]bool{"ok": true}, f(q) }
}

var (
	lastSeen struct {
		sync.Mutex
		t time.Time
	}
	mutate sync.Mutex // các thao tác thay đổi máy chạy lần lượt
	quit   = func() { os.Exit(0) }
)

func routes() map[string]handler {
	return map[string]handler{
		"GET info": func(*http.Request, req) (any, error) {
			host, _ := os.Hostname()
			return map[string]any{"admin": isAdmin, "version": version, "host": host}, nil
		},
		"GET live":      func(*http.Request, req) (any, error) { return liveData(), nil },
		"GET procs":     func(*http.Request, req) (any, error) { return processes(runtime.NumCPU()) },
		"GET hardware":  func(r *http.Request, _ req) (any, error) { return hardware(r.URL.Query().Has("refresh")) },
		"GET drives":    func(*http.Request, req) (any, error) { return drives(), nil },
		"GET clean":     func(*http.Request, req) (any, error) { return categories, nil },
		"GET scan":      func(r *http.Request, _ req) (any, error) { return scanCategory(r.Context(), r.URL.Query().Get("id")) },
		"GET services":  func(*http.Request, req) (any, error) { return services() },
		"GET startup":   func(*http.Request, req) (any, error) { return startupItems(), nil },
		"GET apps":      func(*http.Request, req) (any, error) { return apps(), nil },
		"GET leftovers": func(*http.Request, req) (any, error) { return leftovers(), nil },
		"GET journal":   func(*http.Request, req) (any, error) { return journal(), nil },
		"GET tree":      func(r *http.Request, _ req) (any, error) { return treeView(r.URL.Query().Get("path")) },
		"GET disks":     func(*http.Request, req) (any, error) { return physicalDisks(), nil },
		"GET dev":       func(*http.Request, req) (any, error) { return devState(), nil },
		"GET devextra":  func(*http.Request, req) (any, error) { return devExtras(), nil },
		"POST dev":      act(func(q req) error { return startDev(q.Path) }),
		"POST devstop": act(func(req) error {
			devJob.Lock()
			defer devJob.Unlock()
			if devJob.cancel != nil {
				devJob.cancel()
			}
			return nil
		}),
		"GET monitor": func(r *http.Request, _ req) (any, error) {
			h, _ := strconv.Atoi(r.URL.Query().Get("hours"))
			return monitorInfo(h), nil
		},
		"POST monset":  act(func(q req) error { return setMonitorRAM(q.Limit) }),
		"POST montest": act(func(req) error { return signal(monTest) }),
		"GET memory":   func(*http.Request, req) (any, error) { return memoryInfo(runtime.NumCPU()) },
		"GET tabs":     func(*http.Request, req) (any, error) { return browserTabs() },
		"GET dupes":    func(*http.Request, req) (any, error) { return dupState(), nil },
		"GET devices":  func(*http.Request, req) (any, error) { return devicesInfo() },
		"GET sensors":  func(*http.Request, req) (any, error) { return sensorsInfo(), nil },
		"GET health":   func(*http.Request, req) (any, error) { return healthInfo() },
		"POST dupes":   act(func(q req) error { return startDupes(q.Path, q.Least) }),
		"POST dupstop": act(func(req) error {
			dup.Lock()
			defer dup.Unlock()
			if dup.cancel != nil {
				dup.cancel()
			}
			return nil
		}),
		"GET analyze": func(*http.Request, req) (any, error) { return analyzeState(), nil },

		// Hai cửa duy nhất dẫn tới sửa/xóa: lập danh sách (chỉ đọc), rồi duyệt.
		"POST plan":    func(_ *http.Request, q req) (any, error) { return makePlan(q) },
		"POST approve": func(_ *http.Request, q req) (any, error) { return approve(q) },
		"POST items":   func(_ *http.Request, q req) (any, error) { return planItems(q) },
		"POST cancel":  act(func(q req) error { cancelPlan(q.Plan); return nil }),

		"POST settings": act(func(q req) error { return openSettings(q.ID) }),
		"POST open":     act(func(q req) error { return openPath(q.Path) }),
		"POST analyze":  act(func(q req) error { return startAnalyze(q.Path) }),
		"POST stop": act(func(req) error {
			job.Lock()
			defer job.Unlock()
			if job.cancel != nil {
				job.cancel()
			}
			return nil
		}),
		"POST elevate": act(func(req) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if err := shellRun("runas", exe, ""); err != nil {
				return errors.New("Bạn đã từ chối cấp quyền. Các mục hệ thống vẫn đang khóa")
			}
			time.AfterFunc(400*time.Millisecond, quit)
			return nil
		}),
	}
}

// serve chỉ lắng nghe trên 127.0.0.1. Mọi API đòi token ngẫu nhiên sinh mỗi lần
// chạy và kiểm tra Host, để trang web hay phần mềm khác trong máy không gọi được.
func serve(addr, token string) (string, string, error) {
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return "", "", err
	}
	if token == "" {
		token = rand.Text()
	}
	host := ln.Addr().String()
	tickets.token = token
	sub, _ := fs.Sub(uiFS, "ui")
	static := http.FileServerFS(sub)
	rs := routes()
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:")
		name, ok := strings.CutPrefix(r.URL.Path, "/api/")
		if !ok {
			static.ServeHTTP(w, r)
			return
		}
		if name == "hello" && r.Method == "POST" {
			var q struct{ Ticket string }
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q)
			t, ok := tickets.redeem(q.Ticket)
			if !ok {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			lastSeen.Lock()
			lastSeen.t = time.Now()
			lastSeen.Unlock()
			h.Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"token": t})
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(token)) != 1 {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		lastSeen.Lock()
		lastSeen.t = time.Now()
		lastSeen.Unlock()
		f, ok := rs[r.Method+" "+name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		var q req
		if r.Method == "POST" {
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&q) != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			mutate.Lock()
			defer mutate.Unlock()
		}
		v, err := f(r, q)
		h.Set("Content-Type", "application/json; charset=utf-8")
		if err != nil {
			log.Printf("%s %s: %v", r.Method, name, err)
			w.WriteHeader(http.StatusUnprocessableEntity)
			v = map[string]string{"error": err.Error()}
		}
		body, err := json.Marshal(v)
		if err != nil { // trước đây lỗi này im lặng khiến giao diện trống mà không rõ vì sao
			logOnce("%s không gửi được kết quả: %v", name, err)
			w.WriteHeader(http.StatusInternalServerError)
			body = []byte(`{"error":"Dữ liệu trả về bị lỗi, xem nhật ký"}`)
		}
		w.Write(body)
	})
	go (&http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}).Serve(ln)
	return host, token, nil
}
