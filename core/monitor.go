package core

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type AppRAM struct {
	N string `json:"n"`
	B int64  `json:"b"`
}

// Sample là một lần đo của chế độ theo dõi nền, mỗi phút một lần.
type Sample struct {
	T     int64                `json:"t"` // mili giây
	Used  uint64               `json:"used"`
	Total uint64               `json:"total"`
	CPU   float64              `json:"cpu"`
	GPU   float64              `json:"gpu"`
	Temp  float64              `json:"temp"` // GPU, 0 = không đo được
	Free  map[string][2]uint64 `json:"free,omitempty"`
	Apps  []AppRAM             `json:"apps,omitempty"`
}

type Alert struct {
	T     int64  `json:"t"`
	Key   string `json:"key"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

// DiskNote là một ổ cứng cần báo và lý do.
type DiskNote struct {
	Name, Text string
	Slow       bool // chuyện kéo dài nhiều tháng như hao mòn: nhắc mỗi tuần thay vì mỗi ngày
}

// Watcher quyết định khi nào đáng làm phiền: phải kéo dài đủ lâu, và cùng một
// chuyện không nhắc lại trong thời gian chờ.
type Watcher struct {
	RAMPct int // ngưỡng RAM
	hist   []Sample
	last   map[string]int64
}

const minute = int64(time.Minute / time.Millisecond)

func gb(b int64) string {
	s := fmt.Sprintf("%.1f", float64(b)/(1<<30))
	return strings.Replace(s, ".", ",", 1) + " GB"
}

// Seed nạp các cảnh báo đã gửi, để khởi động lại máy không bị nhắc lại từ đầu.
func (w *Watcher) Seed(old []Alert) {
	w.last = map[string]int64{}
	for _, a := range old {
		w.last[a.Key] = max(w.last[a.Key], a.T)
	}
}

func (w *Watcher) Add(s Sample, badDisks []DiskNote) []Alert {
	if w.last == nil {
		w.last = map[string]int64{}
	}
	// Máy ngủ dậy: số cũ không còn liền mạch để so sánh.
	if n := len(w.hist); n > 0 && s.T-w.hist[n-1].T > 10*minute {
		w.hist = nil
	}
	w.hist = append(w.hist, s)
	if len(w.hist) > 180 {
		w.hist = w.hist[1:]
	}
	var out []Alert
	fire := func(key string, wait int64, title, text string) {
		if t, ok := w.last[key]; ok && s.T-t < wait*minute {
			return
		}
		w.last[key] = s.T
		out = append(out, Alert{s.T, key, title, text})
	}
	held := func(n int, f func(Sample) bool) bool {
		if len(w.hist) < n {
			return false
		}
		return !slices.ContainsFunc(w.hist[len(w.hist)-n:], func(x Sample) bool { return !f(x) })
	}
	limit := float64(cmp.Or(w.RAMPct, 90)) / 100
	if held(5, func(x Sample) bool { return x.Total > 0 && float64(x.Used) >= limit*float64(x.Total) }) {
		var top []string
		for _, a := range s.Apps[:min(3, len(s.Apps))] {
			top = append(top, a.N+" "+gb(a.B))
		}
		fire("ram", 120, fmt.Sprintf("RAM đã dùng %d%%", s.Used*100/s.Total), "Nhiều nhất: "+strings.Join(top, ", "))
	}
	if held(3, func(x Sample) bool { return x.Temp >= 90 }) {
		fire("gpu", 60, fmt.Sprintf("GPU đang nóng %.0f °C", s.Temp), "Kiểm tra quạt và luồng gió của máy")
	}
	for d, f := range s.Free {
		if f[1] > 0 && (f[0] < f[1]/20 || strings.EqualFold(d, "C:") && f[0] < 10<<30) {
			fire("disk"+d, 24*60, "Ổ "+d+" sắp đầy", "Chỉ còn trống "+gb(int64(f[0]))+". Mở WinCare để xem thứ gì chiếm chỗ")
		}
	}
	for _, d := range badDisks {
		wait := int64(24 * 60)
		if d.Slow {
			wait *= 7
		}
		fire("health"+d.Name, wait, "Ổ cứng "+d.Name+" cần chú ý", d.Text+". Hãy sao lưu dữ liệu quan trọng")
	}
	for _, a := range s.Apps {
		if from, ok := w.growing(a.N); ok {
			fire("leak"+a.N, 12*60, a.N+" đang tăng RAM liên tục", fmt.Sprintf("Từ %s lên %s trong %d phút. Khởi động lại ứng dụng này sẽ lấy lại RAM", gb(from), gb(a.B), len(w.hist)))
		}
	}
	return out
}

// growing nhận ra rò rỉ bộ nhớ: tăng đều suốt ít nhất 2 giờ, không phải nhảy vọt
// một lần khi mở thêm dự án hay tab.
func (w *Watcher) growing(app string) (from int64, ok bool) {
	if len(w.hist) < 120 {
		return 0, false
	}
	var ys []float64
	for _, s := range w.hist {
		for _, a := range s.Apps {
			if a.N == app {
				ys = append(ys, float64(a.B))
			}
		}
	}
	n := float64(len(ys))
	if len(ys) < len(w.hist)*9/10 {
		return 0, false
	}
	first, last := ys[0], ys[len(ys)-1]
	if last-first < 1.5*(1<<30) || last < first*1.8 {
		return 0, false
	}
	var sx, sy, sxx, sxy, syy float64
	for i, y := range ys {
		x := float64(i)
		sx, sy, sxx, sxy, syy = sx+x, sy+y, sxx+x*x, sxy+x*y, syy+y*y
	}
	cov, vx, vy := n*sxy-sx*sy, n*sxx-sx*sx, n*syy-sy*sy
	return int64(first), vx > 0 && vy > 0 && cov > 0 && cov*cov/(vx*vy) > .9 // R bình phương
}

// ---------- Lịch sử trên đĩa: mỗi ngày một file, mỗi dòng một lần đo ----------

func HistoryFile(t time.Time) string { return t.Format("2006-01-02") + ".jsonl" }

func ReadHistory(dir string, since time.Time) []Sample {
	var out []Sample
	for d := since; !d.After(time.Now().Add(24 * time.Hour)); d = d.Add(24 * time.Hour) {
		f, err := os.Open(filepath.Join(dir, HistoryFile(d)))
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 1<<20)
		for sc.Scan() {
			var s Sample
			// Dòng cuối có thể dở dang nếu máy tắt đột ngột: bỏ qua.
			if json.Unmarshal(sc.Bytes(), &s) == nil && s.T >= since.UnixMilli() && s.Total > 0 {
				out = append(out, s)
			}
		}
		f.Close()
	}
	return out
}

type AppStat struct {
	Name string `json:"name"`
	Avg  int64  `json:"avg"`
	Max  int64  `json:"max"`
}

type Summary struct {
	Points [][4]float64 `json:"points"` // thời điểm, % RAM, % CPU, nhiệt độ GPU
	Apps   []AppStat    `json:"apps"`
	Count  int          `json:"count"`
}

// Summarize gộp lịch sử thành tối đa n điểm, giữ giá trị cao nhất mỗi khoảng để
// đỉnh ngắn không biến mất.
func Summarize(ss []Sample, n int) Summary {
	r := Summary{Points: [][4]float64{}, Apps: []AppStat{}, Count: len(ss)}
	step := max(1, (len(ss)+n-1)/max(n, 1))
	for i := 0; i < len(ss); i += step {
		var p [4]float64
		for _, s := range ss[i:min(i+step, len(ss))] {
			p[0] = float64(s.T)
			p[1] = max(p[1], float64(s.Used)/float64(s.Total)*100)
			p[2], p[3] = max(p[2], s.CPU), max(p[3], s.Temp)
		}
		r.Points = append(r.Points, p)
	}
	sum, top := map[string]int64{}, map[string]int64{}
	for _, s := range ss {
		for _, a := range s.Apps {
			sum[a.N] += a.B
			top[a.N] = max(top[a.N], a.B)
		}
	}
	for k, v := range sum {
		r.Apps = append(r.Apps, AppStat{k, v / int64(len(ss)), top[k]})
	}
	slices.SortFunc(r.Apps, func(a, b AppStat) int { return cmp.Or(cmp.Compare(b.Avg, a.Avg), cmp.Compare(a.Name, b.Name)) })
	r.Apps = r.Apps[:min(12, len(r.Apps))]
	return r
}

// TopApps gộp các ứng dụng trùng tên hiển thị rồi lấy n mục dùng nhiều RAM nhất.
func TopApps(gs []AppGroup, n int) []AppRAM {
	sum := map[string]int64{}
	for _, g := range gs {
		if g.Kind != "compressed" {
			sum[g.Name] += g.RAM
		}
	}
	out := make([]AppRAM, 0, len(sum))
	for k, v := range sum {
		out = append(out, AppRAM{k, v})
	}
	slices.SortFunc(out, func(a, b AppRAM) int { return cmp.Or(cmp.Compare(b.B, a.B), cmp.Compare(a.N, b.N)) })
	return out[:min(n, len(out))]
}
