//go:build windows

package main

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/shirou/gopsutil/v4/mem"
	"golang.org/x/sys/windows"

	"wincare/core"
)

type rawProc struct {
	pid, ppid   uint32
	created     int64
	name        string
	time        int64 // CPU đã dùng, đơn vị 100 ns
	ram, commit int64
}

// snapshot lấy toàn bộ tiến trình bằng MỘT lời gọi NT thay vì mở từng tiến
// trình, nên rất nhanh và thấy được cả tiến trình hệ thống khi không có admin.
func snapshot() ([]rawProc, error) {
	size := uint32(1 << 20)
	var buf []uint64 // uint64 để đảm bảo canh lề 8 byte
	for {
		buf = make([]uint64, size/8)
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if err == nil {
			break
		}
		if err != windows.STATUS_INFO_LENGTH_MISMATCH || size > 64<<20 {
			return nil, err
		}
		size = max(size*2, need+64<<10)
	}
	out := make([]rawProc, 0, 400)
	base, off := unsafe.Pointer(&buf[0]), uintptr(0)
	for {
		e := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(base, off))
		if e.UniqueProcessID != 0 {
			p := rawProc{pid: uint32(e.UniqueProcessID), ppid: uint32(e.InheritedFromUniqueProcessID), created: e.CreateTime,
				name: e.ImageName.String(), time: e.UserTime + e.KernelTime, ram: e.WorkingSetPrivateSize, commit: int64(e.PrivatePageCount)}
			if p.ram <= 0 {
				p.ram = int64(e.WorkingSetSize)
			}
			out = append(out, p)
		}
		if e.NextEntryOffset == 0 {
			return out, nil
		}
		off += uintptr(e.NextEntryOffset)
	}
}

// cpuMeter tính % CPU từ hai lần đo liên tiếp. Mỗi trang dùng bộ đo riêng.
type cpuMeter struct {
	sync.Mutex
	at   time.Time
	prev map[uint32]rawProc
}

func (m *cpuMeter) measure(ps []rawProc, ncpu int) map[uint32]float64 {
	m.Lock()
	defer m.Unlock()
	now, cur, out := time.Now(), map[uint32]rawProc{}, map[uint32]float64{}
	elapsed := float64(now.Sub(m.at).Nanoseconds()) / 100 * float64(ncpu)
	for _, p := range ps {
		cur[p.pid] = p
		if old, ok := m.prev[p.pid]; ok && old.created == p.created && p.time >= old.time && elapsed > 0 {
			out[p.pid] = float64(p.time-old.time) / elapsed * 100
		}
	}
	m.prev, m.at = cur, now
	return out
}

// procInfo không đổi suốt đời tiến trình nên chỉ đọc một lần.
type procInfo struct{ path, cmd, desc, company string }

var procCache struct {
	sync.Mutex
	m map[[2]int64]procInfo
	v map[string][2]string // đường dẫn -> mô tả, hãng
}

func readProc(pid uint32) (i procInfo) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	path := make([]uint16, 32768)
	n := uint32(len(path))
	if windows.QueryFullProcessImageName(h, 0, &path[0], &n) == nil {
		i.path = windows.UTF16ToString(path[:n])
	}
	buf := make([]uint64, 1024)
	for range 2 {
		var need uint32
		size := uint32(len(buf) * 8)
		err := windows.NtQueryInformationProcess(h, windows.ProcessCommandLineInformation, unsafe.Pointer(&buf[0]), size, &need)
		if err == nil {
			i.cmd = (*windows.NTUnicodeString)(unsafe.Pointer(&buf[0])).String()
			break
		}
		if need <= size || need > 1<<20 {
			break
		}
		buf = make([]uint64, need/8+1)
	}
	return
}

// fileVersion đọc tên sản phẩm và hãng ghi trong file exe.
func fileVersion(path string) (desc, company string) {
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return
	}
	b := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&b[0])) != nil {
		return
	}
	var lang *[2]uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&b[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&lang), &n) != nil || n < 4 {
		return
	}
	get := func(k string) string {
		var p *uint16
		var n uint32
		if windows.VerQueryValue(unsafe.Pointer(&b[0]), fmt.Sprintf(`\StringFileInfo\%04x%04x\%s`, lang[0], lang[1], k), unsafe.Pointer(&p), &n) != nil || p == nil || n == 0 {
			return ""
		}
		return strings.TrimSpace(windows.UTF16ToString(unsafe.Slice(p, n)))
	}
	return get("FileDescription"), get("CompanyName")
}

func info(p rawProc) procInfo {
	procCache.Lock()
	defer procCache.Unlock()
	if procCache.m == nil {
		procCache.m, procCache.v = map[[2]int64]procInfo{}, map[string][2]string{}
	}
	k := [2]int64{int64(p.pid), p.created}
	i, ok := procCache.m[k]
	if !ok {
		i = readProc(p.pid)
		if i.path != "" {
			v, ok := procCache.v[i.path]
			if !ok {
				v[0], v[1] = fileVersion(i.path)
				procCache.v[i.path] = v
			}
			i.desc, i.company = v[0], v[1]
		}
		procCache.m[k] = i
	}
	return i
}

func dropDead(ps []rawProc) {
	alive := map[[2]int64]bool{}
	for _, p := range ps {
		alive[[2]int64{int64(p.pid), p.created}] = true
	}
	procCache.Lock()
	defer procCache.Unlock()
	for k := range procCache.m {
		if !alive[k] {
			delete(procCache.m, k)
		}
	}
}

// ---------- Cửa sổ đang hiện ----------

var winScan struct {
	sync.Mutex
	pids map[uint32]bool
}

var procTextLen = user32.NewProc("GetWindowTextLengthW")

// NewCallback không bao giờ được giải phóng nên chỉ tạo đúng một lần.
var enumCallback = sync.OnceValue(func() uintptr {
	return syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		if !windows.IsWindowVisible(h) {
			return 1
		}
		if n, _, _ := procTextLen.Call(uintptr(h)); n == 0 {
			return 1
		}
		var cloaked uint32 // cửa sổ ẩn của ứng dụng Store đang ngủ
		if windows.DwmGetWindowAttribute(h, windows.DWMWA_CLOAKED, unsafe.Pointer(&cloaked), 4) == nil && cloaked != 0 {
			return 1
		}
		var pid uint32
		windows.GetWindowThreadProcessId(h, &pid)
		winScan.pids[pid] = true
		return 1
	})
})

func windowPIDs() map[uint32]bool {
	winScan.Lock()
	defer winScan.Unlock()
	winScan.pids = map[uint32]bool{}
	windows.EnumWindows(enumCallback(), nil)
	return winScan.pids
}

// ---------- API ----------

var memMeter cpuMeter

type memApp struct {
	core.AppGroup
	What string    `json:"what"`
	Svcs []service `json:"svcs,omitempty"`
}

func memoryInfo(ncpu int) (any, error) {
	ps, err := snapshot()
	if err != nil {
		return nil, err
	}
	dropDead(ps)
	cpu, wins := memMeter.measure(ps, ncpu), windowPIDs()
	list, err := services()
	if err != nil {
		logOnce("trang Bộ nhớ không đọc được dịch vụ: %v", err)
	}
	byPID, byName := map[uint32][]string{}, map[string]service{}
	for _, s := range list {
		if s.Running && s.PID != 0 {
			byPID[s.PID] = append(byPID[s.PID], s.Name)
			byName[s.Name] = s
		}
	}
	in := make([]core.Proc, 0, len(ps))
	var sum int64
	for _, p := range ps {
		i := info(p)
		sum += p.ram
		in = append(in, core.Proc{PID: p.pid, PPID: p.ppid, Created: p.created, Name: p.name, Path: i.path, Cmd: i.cmd, Desc: i.desc, Company: i.company,
			RAM: p.ram, Commit: p.commit, CPU: cpu[p.pid], Services: byPID[p.pid], Window: wins[p.pid]})
	}
	apps := []memApp{}
	for _, g := range core.GroupProcs(in, winDir) {
		a := memApp{AppGroup: g, What: procNotes[strings.ToLower(g.Exe)]}
		for _, n := range g.Services {
			a.Svcs = append(a.Svcs, byName[n])
		}
		apps = append(apps, a)
	}
	m, err := mem.VirtualMemory()
	if err != nil {
		return nil, err
	}
	// Phần còn lại là nhân Windows, driver và bộ nhớ dùng chung giữa các tiến trình.
	return map[string]any{"total": m.Total, "used": m.Used, "other": max(0, int64(m.Used)-sum), "apps": apps}, nil
}

// Đọc nhãn tab qua UI Automation, kênh trợ năng mà trình đọc màn hình dùng. Chỉ
// duyệt phần khung trình duyệt, dừng ở Document nên không đọc nội dung trang.
const tabScript = `
Add-Type -AssemblyName UIAutomationClient,UIAutomationTypes
$A=[System.Windows.Automation.AutomationElement]; $T=[System.Windows.Automation.ControlType]; $S=[System.Windows.Automation.TreeScope]
$w=[System.Windows.Automation.TreeWalker]::ControlViewWalker
$names=@{chrome='Chrome';msedge='Edge';brave='Brave';vivaldi='Vivaldi';opera='Opera';browser='Cốc Cốc';chromium='Chromium';firefox='Firefox'}
$script:n=0; $clock=[Diagnostics.Stopwatch]::StartNew()
function Walk($e,$d,$list){
 if($d -gt 25){return}
 $c=$w.GetFirstChild($e)
 while($c -ne $null -and $script:n -lt 8000 -and $clock.Elapsed.TotalSeconds -lt 20){
  $script:n++; $i=$c.Current
  if($i.ControlType -eq $T::TabItem){ [void]$list.Add([string]$i.Name) }
  elseif($i.ControlType -ne $T::Document -and $i.ClassName -ne 'Chrome_RenderWidgetHostHWND'){ Walk $c ($d+1) $list }
  $c=$w.GetNextSibling($c)
 }
}
$out=@()
foreach($cls in 'Chrome_WidgetWin_1','MozillaWindowClass'){
 $q=New-Object System.Windows.Automation.PropertyCondition($A::ClassNameProperty,$cls)
 foreach($win in $A::RootElement.FindAll($S::Children,$q)){
  $p=(Get-Process -Id $win.Current.ProcessId).ProcessName
  if(-not $p -or -not $names.ContainsKey($p)){continue}
  $l=New-Object Collections.ArrayList; Walk $win 0 $l
  $out+=@{browser=$names[$p];tabs=@($l)}
 }
}
@{windows=@($out);visited=$script:n;ms=$clock.ElapsedMilliseconds}|ConvertTo-Json -Depth 4 -Compress`

func browserTabs() (any, error) {
	var r struct {
		Windows []struct {
			Browser string
			Tabs    []string
		}
		Visited, Ms int
	}
	if err := powershell(tabScript, 40*time.Second, &r); err != nil {
		return nil, errors.New("Không đọc được danh sách tab. Hãy mở trình duyệt rồi thử lại")
	}
	names := map[string][]string{}
	for _, w := range r.Windows {
		names[w.Browser] = append(names[w.Browser], w.Tabs...)
	}
	tabs, sized := []core.Tab{}, 0
	for b, n := range names {
		tabs = append(tabs, core.ParseTabs(b, n)...)
	}
	for _, t := range tabs {
		if t.RAM > 0 {
			sized++
		}
	}
	// Chỉ ghi số lượng, không ghi tên trang vào nhật ký.
	logOnce("đọc tab: %d cửa sổ, %d tab, %d tab có số RAM, duyệt %d phần tử trong %d ms", len(r.Windows), len(tabs), sized, r.Visited, r.Ms)
	return map[string]any{"tabs": tabs, "windows": len(r.Windows)}, nil
}
