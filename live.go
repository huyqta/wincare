//go:build windows

package main

import (
	"log"
	"math"
	"runtime"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	gnet "github.com/shirou/gopsutil/v4/net"
)

type sample struct {
	T     int64     `json:"t"`
	CPU   float64   `json:"cpu"`
	RAM   float64   `json:"ram"`
	Used  uint64    `json:"used"`
	Total uint64    `json:"total"`
	Read  float64   `json:"read"` // byte/giây
	Write float64   `json:"write"`
	Down  float64   `json:"down"`
	Up    float64   `json:"up"`
	GPU   []float64 `json:"gpu"`
}

// Bộ lấy mẫu tự ngủ khi không ai xem, để công cụ bảo dưỡng không tự ngốn máy.
var live struct {
	sync.Mutex
	hist    []sample
	lastAsk time.Time
	running bool
	boot    uint64
	gpus    []gpuState
}

func liveData() map[string]any {
	live.Lock()
	defer live.Unlock()
	live.lastAsk = time.Now()
	if !live.running {
		live.running = true
		live.hist = nil
		go sampler()
	}
	if live.boot == 0 {
		live.boot, _ = host.BootTime()
	}
	return map[string]any{"samples": append([]sample{}, live.hist...), "gpus": append([]gpuState{}, live.gpus...), "boot": live.boot, "cores": runtime.NumCPU()}
}

// finite: JSON không biểu diễn được NaN và vô cực, chỉ một số hỏng là cả gói
// dữ liệu không gửi đi được. Đổi về 0 ngay tại nguồn.
func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

func (s *sample) finite() {
	for _, p := range []*float64{&s.CPU, &s.RAM, &s.Read, &s.Write, &s.Down, &s.Up} {
		*p = finite(*p)
	}
}

// gpuLoop chạy riêng: driver đồ họa có treo thì CPU, RAM, ổ đĩa vẫn đo bình thường.
func gpuLoop() {
	defer guard("đọc GPU")
	for {
		live.Lock()
		idle := time.Since(live.lastAsk) > 8*time.Second
		live.Unlock()
		if !idle {
			start := time.Now()
			warn := time.AfterFunc(5*time.Second, func() { logOnce("đọc GPU bị treo ở bước: %v", gpuStep.Load()) })
			gs := gpuOnce().read()
			warn.Stop()
			if d := time.Since(start); d > time.Second {
				logOnce("đọc GPU chậm hơn 1 giây, bước cuối: %v", gpuStep.Load())
			}
			for i := range gs {
				for _, p := range []*float64{&gs[i].Load, &gs[i].Temp, &gs[i].TempWarn, &gs[i].Watt} {
					if v := finite(*p); v != *p {
						logOnce("GPU %s trả về số không hợp lệ", gs[i].Name)
						*p = v
					}
				}
			}
			live.Lock()
			live.gpus = gs
			live.Unlock()
		}
		time.Sleep(time.Second)
	}
}

var startGPU sync.Once

func sampler() {
	startGPU.Do(func() { go gpuLoop() })
	defer func() { // nếu lỗi, lần gọi sau sẽ khởi động lại bộ lấy mẫu
		if r := recover(); r != nil {
			log.Print("lỗi bộ lấy mẫu: ", r)
			live.Lock()
			live.running = false
			live.Unlock()
		}
	}()
	type counters struct{ r, w, d, u uint64 }
	read := func() (c counters) {
		if io, err := disk.IOCounters(); err == nil {
			for _, d := range io {
				c.r += d.ReadBytes
				c.w += d.WriteBytes
			}
		}
		if n, err := gnet.IOCounters(false); err == nil && len(n) > 0 {
			c.d, c.u = n[0].BytesRecv, n[0].BytesSent
		}
		return
	}
	rate := func(a, b uint64, s float64) float64 {
		if b < a || s <= 0 {
			return 0
		}
		return float64(b-a) / s
	}
	cpu.Percent(0, false)
	prev, at := read(), time.Now()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for range tick.C {
		s := sample{T: time.Now().UnixMilli()}
		if c, err := cpu.Percent(0, false); err == nil && len(c) > 0 {
			s.CPU = c[0]
		}
		if m, err := mem.VirtualMemory(); err == nil {
			s.RAM, s.Used, s.Total = m.UsedPercent, m.Used, m.Total
		}
		cur, now := read(), time.Now()
		sec := now.Sub(at).Seconds()
		s.Read, s.Write = rate(prev.r, cur.r, sec), rate(prev.w, cur.w, sec)
		s.Down, s.Up = rate(prev.d, cur.d, sec), rate(prev.u, cur.u, sec)
		prev, at = cur, now

		s.finite()
		live.Lock()
		gpus := live.gpus
		live.Unlock()
		s.GPU = []float64{}
		for _, g := range gpus {
			s.GPU = append(s.GPU, g.Load)
		}
		live.Lock()
		live.hist = append(live.hist, s)
		if len(live.hist) > 90 {
			live.hist = live.hist[1:]
		}
		if time.Since(live.lastAsk) > 8*time.Second {
			live.running = false
			live.Unlock()
			return
		}
		live.Unlock()
	}
}
