//go:build windows

package main

import (
	"log"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"wincare/core"
)

// Theo dõi GPU bằng hai nguồn có sẵn của Windows, giống Task Manager:
//   - bộ đếm hiệu năng (PDH) cho mức sử dụng và bộ nhớ;
//   - D3DKMT cho tên, nhiệt độ, quạt, công suất do driver báo.
// Card NVIDIA có thêm NVML (cài kèm driver) để đọc quạt và công suất chính xác.

var (
	pdh        = windows.NewLazySystemDLL("pdh.dll")
	pdhOpen    = pdh.NewProc("PdhOpenQueryW")
	pdhAdd     = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollect = pdh.NewProc("PdhCollectQueryData")
	pdhArray   = pdh.NewProc("PdhGetFormattedCounterArrayW")
	gdi32      = windows.NewLazySystemDLL("gdi32.dll")
	kmtEnum    = gdi32.NewProc("D3DKMTEnumAdapters2")
	kmtQuery   = gdi32.NewProc("D3DKMTQueryAdapterInfo")
	kmtClose   = gdi32.NewProc("D3DKMTCloseAdapter")
	nvml       = windows.NewLazySystemDLL("nvml.dll")
)

type gpuState struct {
	Name     string  `json:"name"`
	Load     float64 `json:"load"`
	Used     uint64  `json:"used"`  // bộ nhớ riêng đang dùng
	Total    uint64  `json:"total"` // bộ nhớ riêng, 0 = không rõ
	Shared   uint64  `json:"shared"`
	Temp     float64 `json:"temp"` // 0 = driver không báo
	TempWarn float64 `json:"tempWarn"`
	Fan      uint32  `json:"fan"`    // vòng/phút
	FanPct   int     `json:"fanPct"` // -1 = không rõ
	Watt     float64 `json:"watt"`
	luid     string
	handle   uint32
}

type gpuReader struct {
	query, load, dedicated, shared uintptr
	adapters                       []gpuState
	at                             time.Time
	nv                             []nvCard
}

type nvCard struct {
	name string
	dev  uintptr
}

func findProcs(ps ...*windows.LazyProc) bool {
	for _, p := range ps {
		if p.Find() != nil {
			return false
		}
	}
	return true
}

func newGPUReader() *gpuReader {
	g := &gpuReader{}
	if findProcs(pdhOpen, pdhAdd, pdhCollect, pdhArray) {
		if r, _, _ := pdhOpen.Call(0, 0, uintptr(unsafe.Pointer(&g.query))); r == 0 {
			for path, c := range map[string]*uintptr{`\GPU Engine(*)\Utilization Percentage`: &g.load,
				`\GPU Adapter Memory(*)\Dedicated Usage`: &g.dedicated, `\GPU Adapter Memory(*)\Shared Usage`: &g.shared} {
				p, _ := windows.UTF16PtrFromString(path)
				if r, _, _ := pdhAdd.Call(g.query, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(c))); r != 0 {
					log.Printf("bộ đếm %s: 0x%X", path, r)
					*c = 0
				}
			}
			pdhCollect.Call(g.query)
		}
	}
	g.openNVML()
	return g
}

// counters đọc một bộ đếm có nhiều thực thể: tên -> giá trị.
func counters(c uintptr) map[string]float64 {
	out := map[string]float64{}
	if c == 0 {
		return out
	}
	type item struct {
		name   *uint16
		status uint32
		_      uint32
		value  float64
	}
	const moreData = 0x800007D2
	var size, n uint32
	r, _, _ := pdhArray.Call(c, 0x200, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), 0)
	for range 3 {
		if uint32(r) != moreData || size == 0 {
			return out
		}
		buf := make([]uint64, size/8+1)
		size = uint32(len(buf) * 8)
		if r, _, _ = pdhArray.Call(c, 0x200, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0]))); r == 0 {
			for _, it := range unsafe.Slice((*item)(unsafe.Pointer(&buf[0])), n) {
				if finite(it.value) != it.value {
					logOnce("bộ đếm GPU trả về số không hợp lệ, đã bỏ qua")
					continue
				}
				if it.status <= 1 { // VALID_DATA hoặc NEW_DATA
					out[windows.UTF16PtrToString(it.name)] += it.value
				}
			}
			return out
		}
	}
	return out
}

func kmt(handle, kind uint32, p unsafe.Pointer, size uintptr) bool {
	q := struct {
		h, kind uint32
		data    unsafe.Pointer
		size    uint32
	}{handle, kind, p, uint32(size)}
	r, _, _ := kmtQuery.Call(uintptr(unsafe.Pointer(&q)))
	return int32(r) >= 0
}

func (g *gpuReader) enumerate() {
	gpuStep.Store("liệt kê card")
	for _, a := range g.adapters {
		kmtClose.Call(uintptr(unsafe.Pointer(&a.handle)))
	}
	g.adapters, g.at = nil, time.Now()
	if !findProcs(kmtEnum, kmtQuery, kmtClose) {
		return
	}
	type info struct {
		h       uint32
		lo      uint32
		hi      int32
		sources uint32
		_       uint32
	}
	var list [32]info
	req := struct {
		n uint32
		p *info
	}{uint32(len(list)), &list[0]}
	if r, _, _ := kmtEnum.Call(uintptr(unsafe.Pointer(&req))); int32(r) < 0 {
		log.Printf("liệt kê GPU: 0x%X", uint32(r))
		return
	}
	for _, i := range list[:min(int(req.n), len(list))] {
		a := gpuState{handle: i.h, luid: luidText(uint32(i.hi), i.lo), FanPct: -1}
		var kind uint32
		var reg [4][260]uint16
		// ADAPTERTYPE: bit 0 = dựng hình được, bit 2 = thiết bị phần mềm.
		if !kmt(i.h, 15, unsafe.Pointer(&kind), 4) || kind&1 == 0 || kind&4 != 0 || !kmt(i.h, 8, unsafe.Pointer(&reg), unsafe.Sizeof(reg)) {
			kmtClose.Call(uintptr(unsafe.Pointer(&i.h)))
			continue
		}
		a.Name = windows.UTF16ToString(reg[0][:])
		var seg [3]uint64
		if kmt(i.h, 3, unsafe.Pointer(&seg), unsafe.Sizeof(seg)) {
			a.Total = seg[0]
		}
		var caps struct {
			idx                    uint32
			mem, pcie              uint64
			maxFan, maxTemp, warnT uint32
		}
		if kmt(i.h, 63, unsafe.Pointer(&caps), unsafe.Sizeof(caps)) {
			a.TempWarn = float64(caps.warnT) / 10
		}
		logOnce("GPU: %s, luid %s, bộ nhớ %d MB", a.Name, a.luid, a.Total>>20)
		g.adapters = append(g.adapters, a)
	}
}

func luidText(hi, lo uint32) string {
	const d = "0123456789abcdef"
	f := func(v uint32) string {
		b := []byte("0x00000000")
		for i := 9; i > 1; i-- {
			b[i] = d[v&15]
			v >>= 4
		}
		return string(b)
	}
	return f(hi) + "_" + f(lo)
}

func (g *gpuReader) read() []gpuState {
	if time.Since(g.at) > time.Minute { // cắm thêm card ngoài, đổi driver
		g.enumerate()
	}
	gpuStep.Store("lấy bộ đếm PDH")
	if g.query != 0 {
		pdhCollect.Call(g.query)
	}
	gpuStep.Store("đọc bộ đếm PDH")
	// Cộng theo từng bộ phận của GPU rồi lấy bộ phận bận nhất, như Task Manager.
	engines := map[string]map[string]float64{}
	for n, v := range counters(g.load) {
		if l, e, ok := core.GPUInstance(n); ok {
			if engines[l] == nil {
				engines[l] = map[string]float64{}
			}
			engines[l][e] += v
		}
	}
	mem := func(c uintptr) map[string]uint64 {
		m := map[string]uint64{}
		for n, v := range counters(c) {
			if l, _, ok := core.GPUInstance(n); ok && v > 0 {
				m[l] += uint64(v)
			}
		}
		return m
	}
	ded, sh := mem(g.dedicated), mem(g.shared)
	gpuStep.Store("đọc nhiệt độ từ driver")
	out := append([]gpuState{}, g.adapters...)
	for i := range out {
		a := &out[i]
		for _, v := range engines[a.luid] {
			a.Load = max(a.Load, v)
		}
		a.Load = min(a.Load, 100)
		a.Used, a.Shared = ded[a.luid], sh[a.luid]
		var p struct {
			idx                                uint32
			freq, maxFreq, maxOC, memBW, pcieB uint64
			fan, power, temp                   uint32
			state                              uint8
		}
		if kmt(a.handle, 62, unsafe.Pointer(&p), unsafe.Sizeof(p)) {
			// Nhiệt độ theo phần mười độ C. Ngoài khoảng hợp lý thì coi như không có.
			if t := float64(p.temp) / 10; t > 0 && t < 130 {
				a.Temp = t
			}
			if p.fan < 20000 {
				a.Fan = p.fan
			}
		}
	}
	gpuStep.Store("NVML")
	g.readNVML(out)
	gpuStep.Store("xong")
	return out
}

func (g *gpuReader) openNVML() {
	initP, count, byIndex, nameP := nvml.NewProc("nvmlInit_v2"), nvml.NewProc("nvmlDeviceGetCount_v2"), nvml.NewProc("nvmlDeviceGetHandleByIndex_v2"), nvml.NewProc("nvmlDeviceGetName")
	if nvml.Load() != nil || !findProcs(initP, count, byIndex, nameP) {
		return
	}
	if r, _, _ := initP.Call(); r != 0 {
		return
	}
	var n uint32
	count.Call(uintptr(unsafe.Pointer(&n)))
	for i := range min(n, 8) {
		var dev uintptr
		buf := make([]byte, 96)
		if r, _, _ := byIndex.Call(uintptr(i), uintptr(unsafe.Pointer(&dev))); r != 0 {
			continue
		}
		nameP.Call(dev, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		g.nv = append(g.nv, nvCard{windows.ByteSliceToString(buf), dev})
	}
}

func (g *gpuReader) readNVML(out []gpuState) {
	get := func(proc string, args ...uintptr) (uint32, bool) {
		var v uint32
		p := nvml.NewProc(proc)
		if p.Find() != nil {
			return 0, false
		}
		r, _, _ := p.Call(append(args, uintptr(unsafe.Pointer(&v)))...)
		return v, r == 0
	}
	used := map[int]bool{}
	for _, c := range g.nv {
		for i := range out {
			// NVML bỏ hoặc giữ chữ "NVIDIA" tùy phiên bản driver.
			if used[i] || !strings.Contains(strings.ToLower(out[i].Name), strings.ToLower(strings.TrimPrefix(c.name, "NVIDIA "))) {
				continue
			}
			used[i] = true
			if v, ok := get("nvmlDeviceGetFanSpeed", c.dev); ok && v <= 200 {
				out[i].FanPct = int(v)
			}
			if v, ok := get("nvmlDeviceGetPowerUsage", c.dev); ok {
				out[i].Watt = math.Round(float64(v)/100) / 10
			}
			if v, ok := get("nvmlDeviceGetTemperature", c.dev, 0); ok && v > 0 && v < 130 {
				out[i].Temp = float64(v)
			}
			break
		}
	}
}

// gpuStep ghi bước đang làm để nhật ký chỉ đúng chỗ khi driver bị treo.
var gpuStep atomic.Value

// Một luồng duy nhất dùng bộ đọc này (gpuLoop), nên chỉ cần tạo một lần.
var gpuOnce = sync.OnceValue(newGPUReader)
