//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"wincare/core"
)

// Theo dõi nền là một tiến trình riêng chạy quyền thường, khởi động cùng Windows.
// Cố ý KHÔNG chạy quyền quản trị: file exe nằm ở thư mục người dùng ghi được, nếu
// tự chạy bằng quyền quản trị thì phần mềm độc hại chỉ cần thay file là chiếm máy.
// Đổi lại nó không đọc được S.M.A.R.T., chỉ biết kết luận khỏe hay hỏng của Windows.

const (
	monName  = "WinCareMonitor"
	monMutex = `Local\WinCareMonitor`
	monStop  = `Local\WinCareMonitorStop`
	monTest  = `Local\WinCareMonitorTest`
	keepDays = 30
)

func monDir() string  { return filepath.Join(logDir(), "monitor") }
func histDir() string { return filepath.Join(monDir(), "history") }
func monExe() string  { return filepath.Join(logDir(), "bin", monName+".exe") }

type monSettings struct {
	RAM int `json:"ram"`
}

func loadSettings() monSettings {
	s := monSettings{RAM: 90}
	if b, err := os.ReadFile(filepath.Join(monDir(), "settings.json")); err == nil {
		json.Unmarshal(b, &s)
	}
	if s.RAM < 50 || s.RAM > 99 {
		s.RAM = 90
	}
	return s
}

// ownWrite ghi file trong thư mục của WinCare qua os.Root, để khi có quyền quản
// trị không bị dẫn đi ghi vào chỗ khác bằng liên kết.
func ownWrite(rel string, data []byte, add bool) error {
	os.MkdirAll(logDir(), 0o755)
	if fi, err := os.Lstat(logDir()); err != nil || fi.Mode().Type() != os.ModeDir {
		return errors.New("Thư mục dữ liệu của WinCare không hợp lệ")
	}
	root, err := os.OpenRoot(logDir())
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		return err
	}
	mode := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if add {
		mode = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := root.OpenFile(rel, mode, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// ---------- Điều khiển từ phần lõi ----------

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func monRunning() bool {
	h, err := windows.OpenMutex(windows.SYNCHRONIZE, false, u16(monMutex))
	if err != nil {
		return false
	}
	windows.CloseHandle(h)
	return true
}

func signal(name string) error {
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, u16(name))
	if err != nil {
		return errors.New("Chế độ theo dõi nền chưa chạy")
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

func stopMonitor() {
	if signal(monStop) != nil {
		return
	}
	for range 50 {
		if !monRunning() {
			time.Sleep(200 * time.Millisecond) // chờ Windows nhả khóa file exe
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func startMonitor() error {
	var h windows.Handle
	err := errors.New("chưa thử")
	if isAdmin {
		var t windows.Token
		if t, err = shellToken(); err == nil {
			defer t.Close()
			h, err = spawn(monExe(), t, "-monitor")
		}
		if err != nil {
			return errors.New("Đã bật nhưng chưa chạy ngay được. Theo dõi nền sẽ chạy từ lần đăng nhập sau")
		}
	} else if h, err = spawn(monExe(), 0, "-monitor"); err != nil {
		return err
	}
	windows.CloseHandle(h)
	return nil
}

func monCommand() string { return `"` + monExe() + `" -monitor` }

func monEnabled() bool {
	for _, it := range startupItems() {
		if it.hive == "HKCU" && it.appr == "Run" && it.Name == monName {
			return it.Enabled && !it.Missing
		}
	}
	return false
}

func installMonitor() error {
	exe, err := os.Executable()
	if err != nil || strings.EqualFold(exe, monExe()) {
		return err
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(monExe()); err == nil && bytes.Equal(old, b) {
		return nil
	}
	return ownWrite(filepath.Join("bin", monName+".exe"), b, false)
}

// refreshMonitor cập nhật bản sao khi bạn dùng WinCare mới hơn.
func refreshMonitor() {
	defer guard("cập nhật theo dõi nền")
	exe, err := os.Executable()
	if err != nil || strings.EqualFold(exe, monExe()) || !monEnabled() {
		return
	}
	a, err1 := os.ReadFile(exe)
	b, err2 := os.ReadFile(monExe())
	if err1 != nil || err2 != nil || bytes.Equal(a, b) {
		return
	}
	was := monRunning()
	stopMonitor()
	if err := installMonitor(); err != nil {
		log.Printf("không cập nhật được bản theo dõi nền: %v", err)
	} else {
		log.Print("đã cập nhật bản theo dõi nền")
	}
	if was {
		startMonitor()
	}
}

func planMonitor(on bool) ([]action, error) {
	where := `HKCU\` + runKey + ", giá trị " + monName
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	old, oldErr := readRaw(k, monName)
	k.Close()
	before := "(chưa có)"
	if oldErr == nil {
		before = rawText(old)
	}
	write := func(title string, f func(registry.Key) error) error {
		k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		c := change{Kind: "value", Hive: "HKCU", Key: runKey, Text: monName, Title: title, Absent: oldErr != nil}
		if oldErr == nil {
			c.Values = []regValue{old}
		}
		return recorded(c, func() error { return f(k) })
	}
	if !on {
		out := []action{}
		if oldErr == nil {
			out = append(out, action{Title: "Bỏ WinCare khỏi danh sách khởi động cùng Windows", Where: where, Before: before, After: "(xóa)",
				run: func() error {
					return write("Tắt theo dõi nền", func(k registry.Key) error { return k.DeleteValue(monName) })
				}})
		}
		return append(out, action{Title: "Dừng tiến trình theo dõi nền", Where: monExe(), Before: "đang chạy hoặc chờ chạy", After: "đã dừng",
			Note: "Lịch sử đã ghi vẫn được giữ lại.", run: func() error { stopMonitor(); return nil }}), nil
	}
	return []action{
		{Title: "Chép chương trình theo dõi", Where: monExe(), Before: "bản cũ hoặc chưa có", After: "bản " + version, Note: "Để bạn di chuyển hay thay file WinCare.exe mà không ảnh hưởng.",
			run: func() error { stopMonitor(); return installMonitor() }},
		{Title: "Khởi động cùng Windows", Where: where, Before: before, After: monCommand(), Note: "Chạy quyền thường, nằm ở khay hệ thống, đo mỗi phút một lần. Lịch sử tự xóa sau 30 ngày.",
			run: func() error {
				if err := write("Bật theo dõi nền", func(k registry.Key) error { return k.SetStringValue(monName, monCommand()) }); err != nil {
					return err
				}
				return startMonitor()
			}},
	}, nil
}

func readAlerts() []core.Alert {
	out := []core.Alert{}
	b, _ := os.ReadFile(filepath.Join(monDir(), "alerts.jsonl"))
	for l := range bytes.Lines(b) {
		var a core.Alert
		if json.Unmarshal(l, &a) == nil {
			out = append(out, a)
		}
	}
	return out
}

func monitorInfo(hours int) any {
	hours = min(max(hours, 1), keepDays*24)
	h := core.ReadHistory(histDir(), time.Now().Add(-time.Duration(hours)*time.Hour))
	alerts := readAlerts()
	if n := len(alerts); n > 50 {
		alerts = alerts[n-50:]
	}
	return map[string]any{"enabled": monEnabled(), "running": monRunning(), "settings": loadSettings(), "history": core.Summarize(h, 480), "alerts": alerts, "path": monDir()}
}

func setMonitorRAM(pct int) error {
	if pct < 50 || pct > 99 {
		return errors.New("Ngưỡng phải từ 50 đến 99%")
	}
	b, _ := json.Marshal(monSettings{pct})
	return ownWrite(`monitor\settings.json`, b, false)
}

// ---------- Lịch sử sức khỏe ổ cứng ----------

// Mỗi ngày một dòng cho mỗi ổ, ghi khi bạn mở WinCare bằng quyền quản trị.
type smartPoint struct {
	T       int64  `json:"t"`
	Disk    string `json:"disk"` // mã băm, không lưu số sê-ri
	Life    int    `json:"life"`
	Written int64  `json:"written"`
	Bad     int64  `json:"bad"` // sector hỏng hoặc lỗi dữ liệu
}

var smartMu sync.Mutex

// smartTrend ghi điểm mới nếu đã qua một ngày và trả về điểm cũ nhất để so sánh.
func smartTrend(d *physDisk) *smartPoint {
	smartMu.Lock()
	defer smartMu.Unlock()
	sum := sha256.Sum256([]byte(d.Model + "|" + d.Serial))
	p := smartPoint{time.Now().UnixMilli(), hex.EncodeToString(sum[:6]), d.Smart.Life, d.Smart.Written, d.Smart.Bad}
	var first *smartPoint
	var last int64
	b, _ := os.ReadFile(filepath.Join(monDir(), "smart.jsonl"))
	for l := range bytes.Lines(b) {
		var x smartPoint
		if json.Unmarshal(l, &x) == nil && x.Disk == p.Disk {
			if first == nil {
				first = &x
			}
			last = x.T
		}
	}
	if p.T-last > int64(20*time.Hour/time.Millisecond) {
		j, _ := json.Marshal(p)
		if err := ownWrite(`monitor\smart.jsonl`, append(j, '\n'), true); err != nil {
			logOnce("không ghi được lịch sử ổ cứng: %v", err)
		}
	}
	return first
}

// ---------- Tiến trình nền ----------

var (
	uRegisterClass = user32.NewProc("RegisterClassExW")
	uCreateWindow  = user32.NewProc("CreateWindowExW")
	uDefProc       = user32.NewProc("DefWindowProcW")
	uGetMessage    = user32.NewProc("GetMessageW")
	uTranslate     = user32.NewProc("TranslateMessage")
	uDispatch      = user32.NewProc("DispatchMessageW")
	uPost          = user32.NewProc("PostMessageW")
	uQuit          = user32.NewProc("PostQuitMessage")
	uDestroy       = user32.NewProc("DestroyWindow")
	uLoadImage     = user32.NewProc("LoadImageW")
	uPopup         = user32.NewProc("CreatePopupMenu")
	uAppend        = user32.NewProc("AppendMenuW")
	uTrack         = user32.NewProc("TrackPopupMenu")
	uDestroyMenu   = user32.NewProc("DestroyMenu")
	uForeground    = user32.NewProc("SetForegroundWindow")
	uCursor        = user32.NewProc("GetCursorPos")
	uRegMessage    = user32.NewProc("RegisterWindowMessageW")
	shNotifyIcon   = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	kModule        = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
)

// notifyIcon khớp NOTIFYICONDATAW trên Windows 64-bit (976 byte).
type notifyIcon struct {
	size      uint32
	hwnd      uintptr
	id, flags uint32
	callback  uint32
	icon      uintptr
	tip       [128]uint16
	state     uint32
	stateMask uint32
	info      [256]uint16
	version   uint32
	infoTitle [64]uint16
	infoFlags uint32
	guid      windows.GUID
	balloon   uintptr
}

type tray struct {
	hwnd   uintptr
	icon   uintptr
	tip    atomic.Value
	paused atomic.Int64
	reborn uint32
}

const (
	msgTray   = 0x8001
	msgAlert  = 0x8002
	cmdOpen   = 1
	cmdPause  = 2
	cmdExit   = 3
	wmDestroy = 2
	wmClose   = 0x10
)

func (t *tray) send(op, flags uint32, title, text string) bool {
	n := notifyIcon{hwnd: t.hwnd, id: 1, flags: flags, callback: msgTray, icon: t.icon, infoFlags: 2 | 0x80} // cảnh báo, tôn trọng giờ yên lặng
	n.size = uint32(unsafe.Sizeof(n))
	put := func(dst []uint16, s string) {
		u, _ := windows.UTF16FromString(s)
		copy(dst[:len(dst)-1], u)
	}
	tip, _ := t.tip.Load().(string)
	put(n.tip[:], tip)
	put(n.infoTitle[:], title)
	put(n.info[:], text)
	r, _, _ := shNotifyIcon.Call(uintptr(op), uintptr(unsafe.Pointer(&n)))
	return r != 0
}

func (t *tray) add() bool                 { return t.send(0, 1|2|4, "", "") }
func (t *tray) update()                   { t.send(1, 4, "", "") }
func (t *tray) notify(title, text string) { t.send(1, 0x10, title, text) }

func openMain() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if h, err := spawn(exe, 0); err == nil {
		windows.CloseHandle(h)
	}
}

func (t *tray) menu() {
	m, _, _ := uPopup.Call()
	defer uDestroyMenu.Call(m)
	pause := "Tạm dừng cảnh báo 1 giờ"
	if time.Now().UnixMilli() < t.paused.Load() {
		pause = "Bật lại cảnh báo"
	}
	for _, i := range []struct {
		id   uintptr
		text string
	}{{cmdOpen, "Mở WinCare"}, {cmdPause, pause}, {cmdExit, "Dừng theo dõi tới lần đăng nhập sau"}} {
		uAppend.Call(m, 0, i.id, uintptr(unsafe.Pointer(u16(i.text))))
	}
	var pt struct{ x, y int32 }
	uCursor.Call(uintptr(unsafe.Pointer(&pt)))
	uForeground.Call(t.hwnd) // thiếu bước này menu sẽ không tự đóng khi bấm ra ngoài
	r, _, _ := uTrack.Call(m, 0x100|0x2, uintptr(pt.x), uintptr(pt.y), 0, t.hwnd, 0)
	switch r {
	case cmdOpen:
		openMain()
	case cmdPause:
		if time.Now().UnixMilli() < t.paused.Load() {
			t.paused.Store(0)
		} else {
			t.paused.Store(time.Now().Add(time.Hour).UnixMilli())
		}
	case cmdExit:
		uDestroy.Call(t.hwnd)
	}
}

var theTray = &tray{}

func trayProc(h uintptr, msg uint32, wp, lp uintptr) uintptr {
	t := theTray
	switch {
	case msg == msgTray:
		switch uint32(lp) & 0xffff {
		case 0x202, 0x405: // bấm trái, hoặc bấm vào thông báo
			openMain()
		case 0x205:
			t.menu()
		}
		return 0
	case t.reborn != 0 && msg == t.reborn: // Explorer khởi động lại làm mất biểu tượng
		t.add()
		return 0
	case msg == wmClose:
		uDestroy.Call(h)
		return 0
	case msg == wmDestroy:
		t.send(2, 0, "", "")
		uQuit.Call(0)
		return 0
	}
	r, _, _ := uDefProc.Call(h, uintptr(msg), wp, lp)
	return r
}

func runMonitor() {
	startLog("monitor.log")
	m, err := windows.CreateMutex(nil, false, u16(monMutex))
	if err != nil || m == 0 { // đã có một bản đang chạy
		return
	}
	stop, _ := windows.CreateEvent(nil, 0, 0, u16(monStop))
	test, _ := windows.CreateEvent(nil, 0, 0, u16(monTest))

	inst, _, _ := kModule.Call(0)
	cls := u16("WinCareMonitorWindow")
	wc := struct {
		size, style                        uint32
		proc                               uintptr
		clsExtra, wndExtra                 int32
		inst, icon, cursor, bg, menu, name uintptr
		small                              uintptr
	}{proc: windows.NewCallback(trayProc), inst: inst, name: uintptr(unsafe.Pointer(cls))}
	wc.size = uint32(unsafe.Sizeof(wc))
	uRegisterClass.Call(uintptr(unsafe.Pointer(&wc)))
	t := theTray
	t.tip.Store("WinCare đang theo dõi")
	t.icon, _, _ = uLoadImage.Call(inst, 1, 1, 0, 0, 0x40|0x8000)
	r, _, _ := uRegMessage.Call(uintptr(unsafe.Pointer(u16("TaskbarCreated"))))
	t.reborn = uint32(r)
	t.hwnd, _, _ = uCreateWindow.Call(0, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(cls)), 0, 0, 0, 0, 0, 0, 0, inst, 0)
	if t.hwnd == 0 {
		log.Print("không tạo được cửa sổ khay hệ thống")
		return
	}
	ok := t.add()
	for i := 0; !ok && i < 10; i++ { // vừa đăng nhập, Explorer chưa sẵn sàng
		time.Sleep(2 * time.Second)
		ok = t.add()
	}
	log.Printf("bắt đầu theo dõi, biểu tượng khay: %v", ok)

	go func() {
		for {
			r, err := windows.WaitForMultipleObjects([]windows.Handle{stop, test}, false, windows.INFINITE)
			switch {
			case err != nil || r == windows.WAIT_OBJECT_0:
				uPost.Call(t.hwnd, wmClose, 0, 0)
				return
			case r == windows.WAIT_OBJECT_0+1:
				t.notify("Thông báo thử của WinCare", "Cảnh báo thật sẽ hiện giống thế này")
			}
		}
	}()
	go t.sampleLoop()

	var msg [6]uint64 // MSG, 48 byte
	for {
		r, _, _ := uGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		uTranslate.Call(uintptr(unsafe.Pointer(&msg)))
		uDispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	log.Print("dừng theo dõi")
}

func (t *tray) sampleLoop() {
	defer guard("đo theo dõi nền")
	w := core.Watcher{}
	w.Seed(readAlerts())
	gpu := newGPUReader()
	cpu.Percent(0, false)
	var bad []core.DiskNote
	var diskAt time.Time
	for {
		if time.Since(diskAt) > 6*time.Hour {
			diskAt, bad = time.Now(), badDisks()
			prune()
		}
		s := measure(gpu)
		w.RAMPct = loadSettings().RAM
		if s.Total > 0 {
			if b, err := json.Marshal(s); err != nil {
				logOnce("lần đo có số không hợp lệ: %v", err)
			} else if err := ownWrite(filepath.Join(`monitor\history`, core.HistoryFile(time.Now())), append(b, '\n'), true); err != nil {
				logOnce("không ghi được lịch sử: %v", err)
			}
			t.tip.Store(tipText(s))
			t.update()
		}
		for _, a := range w.Add(s, bad) {
			b, _ := json.Marshal(a)
			ownWrite(`monitor\alerts.jsonl`, append(b, '\n'), true)
			if time.Now().UnixMilli() >= t.paused.Load() {
				t.notify(a.Title, a.Text)
			}
		}
		debug.FreeOSMemory() // tiến trình nền phải nhẹ: trả bộ nhớ tạm lại cho Windows sau mỗi lần đo
		time.Sleep(time.Minute)
	}
}

func tipText(s core.Sample) string {
	b := strings.Builder{}
	b.WriteString("WinCare " + version + "\nRAM " + strconv.Itoa(int(s.Used*100/s.Total)) + "%, CPU " + strconv.Itoa(int(s.CPU)) + "%")
	if s.Temp > 0 {
		b.WriteString(", GPU " + strconv.Itoa(int(s.Temp)) + " °C")
	}
	return b.String()
}

func measure(gpu *gpuReader) core.Sample {
	s := core.Sample{T: time.Now().UnixMilli(), Free: map[string][2]uint64{}}
	if m, err := mem.VirtualMemory(); err == nil {
		s.Used, s.Total = m.Used, m.Total
	}
	if c, err := cpu.Percent(0, false); err == nil && len(c) > 0 {
		s.CPU = finite(c[0])
	}
	for _, g := range gpu.read() {
		s.GPU, s.Temp = max(s.GPU, finite(g.Load)), max(s.Temp, finite(g.Temp))
	}
	for _, d := range drives() {
		if d.Fixed && !d.Cloud {
			s.Free[d.Path[:2]] = [2]uint64{d.Free, d.Total}
		}
	}
	ps, err := snapshot()
	if err != nil {
		return s
	}
	dropDead(ps)
	in := make([]core.Proc, 0, len(ps))
	for _, p := range ps {
		i := info(p)
		in = append(in, core.Proc{PID: p.pid, PPID: p.ppid, Created: p.created, Name: p.name, Path: i.path, Cmd: i.cmd, Desc: i.desc, RAM: p.ram})
	}
	s.Apps = core.TopApps(core.GroupProcs(in, winDir), 10)
	return s
}

// badDisks gộp hai nguồn: S.M.A.R.T. của ổ NVMe (đọc được bằng quyền thường) và
// kết luận của Windows cho mọi ổ. Ổ SATA cần quyền quản trị nên chỉ có nguồn sau.
func badDisks() []core.DiskNote {
	var out []core.DiskNote
	seen := map[string]bool{}
	for _, d := range physicalDisks() {
		if d.Smart != nil && d.Smart.Health != "good" {
			name := d.Model
			if len(d.Letters) > 0 {
				name = strings.Join(d.Letters, " ") + " (" + d.Model + ")"
			}
			seen[d.Model] = true
			out = append(out, core.DiskNote{Name: name, Text: strings.Join(d.Smart.Reasons, ". "), Slow: d.Smart.Health == "warn"})
		}
	}
	var r struct{ Bad []string }
	if err := powershell(`@{bad=@(Get-PhysicalDisk|?{$_.HealthStatus -and [string]$_.HealthStatus -ne 'Healthy'}|%{[string]$_.FriendlyName})}|ConvertTo-Json -Compress`, time.Minute, &r); err != nil {
		logOnce("không hỏi được sức khỏe ổ cứng: %v", err)
	}
	for _, n := range r.Bad {
		if !seen[n] {
			out = append(out, core.DiskNote{Name: n, Text: "Windows báo ổ này không còn khỏe"})
		}
	}
	return out
}

// prune xóa lịch sử quá hạn của chính WinCare, chỉ đúng file có tên theo ngày.
func prune() {
	ents, _ := os.ReadDir(histDir())
	for _, e := range ents {
		d, err := time.Parse("2006-01-02.jsonl", e.Name())
		if err == nil && e.Type().IsRegular() && time.Since(d) > (keepDays+1)*24*time.Hour {
			os.Remove(filepath.Join(histDir(), e.Name()))
		}
	}
	if i, err := os.Stat(filepath.Join(monDir(), "alerts.jsonl")); err == nil && i.Size() > 1<<20 {
		if f, err := os.Open(filepath.Join(monDir(), "alerts.jsonl")); err == nil {
			f.Seek(-200<<10, io.SeekEnd)
			b, _ := io.ReadAll(f)
			f.Close()
			ownWrite(`monitor\alerts.jsonl`, b, false)
		}
	}
}
