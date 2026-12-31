package core

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Proc là một tiến trình đọc được từ Windows.
type Proc struct {
	PID, PPID     uint32
	Created       int64
	Name          string // tên file exe
	Path, Cmd     string // rỗng nếu tiến trình được bảo vệ
	Desc, Company string // lấy từ thông tin phiên bản của file
	RAM, Commit   int64
	CPU           float64
	Services      []string // tên dịch vụ chạy bên trong
	Window        bool     // có cửa sổ đang hiện
}

type Part struct {
	Role  string `json:"role"`
	Count int    `json:"count"`
	RAM   int64  `json:"ram"`
	Max   int64  `json:"max"` // tiến trình lớn nhất trong nhóm
}

type AppGroup struct {
	Name     string   `json:"name"`
	Exe      string   `json:"exe"`
	Kind     string   `json:"kind"` // app | background | service | windows | compressed
	Desc     string   `json:"desc"`
	Company  string   `json:"company"`
	Count    int      `json:"count"`
	RAM      int64    `json:"ram"`
	Commit   int64    `json:"commit"`
	CPU      float64  `json:"cpu"`
	Parts    []Part   `json:"parts"`
	Services []string `json:"services,omitempty"`
}

const webview = "msedgewebview2.exe"

// role đọc vai trò của tiến trình con trong trình duyệt và ứng dụng Electron.
func role(p Proc) string {
	if strings.EqualFold(p.Name, webview) {
		return "Trang web nhúng (WebView2)"
	}
	_, rest, ok := strings.Cut(p.Cmd, "--type=")
	if !ok {
		return "Tiến trình chính"
	}
	kind, _, _ := strings.Cut(rest, " ")
	switch strings.Trim(kind, `"`) {
	case "renderer":
		if strings.Contains(p.Cmd, "--extension-process") {
			return "Tiện ích mở rộng"
		}
		return "Trang web, tab"
	case "gpu-process":
		return "Đồ họa"
	case "crashpad-handler":
		return "Ghi báo cáo lỗi"
	case "utility":
		switch {
		case strings.Contains(p.Cmd, "network.mojom"):
			return "Mạng"
		case strings.Contains(p.Cmd, "audio.mojom"):
			return "Âm thanh"
		}
	}
	return "Phụ trợ"
}

// GroupProcs gom tiến trình thành thứ người dùng nhận ra được: 50 tiến trình
// brave.exe là một ứng dụng, còn WebView2 được tính cho ứng dụng đang dùng nó.
func GroupProcs(ps []Proc, winDir string) []AppGroup {
	byPID := map[uint32]Proc{}
	for _, p := range ps {
		byPID[p.PID] = p
	}
	// host: đi ngược lên cha cho tới ứng dụng thật sự chứa trang web nhúng.
	host := func(p Proc) Proc {
		for range 8 {
			if !strings.EqualFold(p.Name, webview) {
				return p
			}
			parent, ok := byPID[p.PPID]
			// PID được dùng lại: "cha" sinh sau con thì không phải cha.
			if !ok || parent.PID == p.PID || parent.Created > p.Created {
				return p
			}
			p = parent
		}
		return p
	}
	win := strings.ToLower(strings.TrimRight(winDir, `\`)) + `\`
	type agg struct {
		g       AppGroup
		window  bool
		windows bool
		parts   map[string]*Part
	}
	groups := map[string]*agg{}
	for _, p := range ps {
		h := host(p)
		key := strings.ToLower(cmp.Or(h.Path, h.Name))
		if len(h.Services) > 0 {
			key = "svc:" + strconv.Itoa(int(h.PID)) // mỗi tiến trình dịch vụ là một dòng
		}
		a := groups[key]
		if a == nil {
			a = &agg{parts: map[string]*Part{}}
			a.g = AppGroup{Name: cmp.Or(h.Desc, strings.TrimSuffix(strings.TrimSuffix(h.Name, ".exe"), ".EXE")), Exe: h.Name, Desc: h.Desc, Company: h.Company, Services: h.Services}
			lp := strings.ToLower(h.Path)
			a.windows = strings.HasPrefix(lp, win) || h.Path == ""
			groups[key] = a
		}
		a.window = a.window || p.Window
		a.g.Count++
		a.g.RAM += p.RAM
		a.g.Commit += p.Commit
		a.g.CPU += p.CPU
		r := role(p)
		pt := a.parts[r]
		if pt == nil {
			pt = &Part{Role: r}
			a.parts[r] = pt
		}
		pt.Count++
		pt.RAM += p.RAM
		pt.Max = max(pt.Max, p.RAM)
	}
	out := []AppGroup{}
	for _, a := range groups {
		switch {
		case strings.EqualFold(a.g.Exe, "Memory Compression"):
			a.g.Kind = "compressed"
		case len(a.g.Services) > 0:
			a.g.Kind = "service"
		case a.windows:
			a.g.Kind = "windows"
		case a.window:
			a.g.Kind = "app"
		default:
			a.g.Kind = "background"
		}
		a.g.Parts = []Part{}
		for _, p := range a.parts {
			a.g.Parts = append(a.g.Parts, *p)
		}
		slices.SortFunc(a.g.Parts, func(x, y Part) int { return cmp.Or(cmp.Compare(y.RAM, x.RAM), cmp.Compare(x.Role, y.Role)) })
		out = append(out, a.g)
	}
	slices.SortFunc(out, func(x, y AppGroup) int { return cmp.Or(cmp.Compare(y.RAM, x.RAM), cmp.Compare(x.Name, y.Name)) })
	return out
}

type Tab struct {
	Title   string `json:"title"`
	Browser string `json:"browser"`
	RAM     int64  `json:"ram"` // 0 = trình duyệt không cho biết
	High    bool   `json:"high"`
	Asleep  bool   `json:"asleep"`
}

// Chromium đặt tên trợ năng cho tab theo mẫu (tab_accessibility.cc):
//
//	"Tên trang - Memory usage - 175 MB"
//	"Tên trang – Mức sử dụng bộ nhớ cao – 1,2 GB"
//
// Tab ngủ thì kết thúc bằng phần "Đã giải phóng 175 MB" nên không khớp mẫu này.
var tabLabel = regexp.MustCompile(`^(.*\S)\s+[-–—]\s+([^-–—]+?)\s+[-–—]\s+([\d.,]+)[\s\x{a0}\x{202f}]*(B|KB|MB|GB|TB)$`)

func ParseTabs(browser string, names []string) []Tab {
	type hit struct {
		title, mid string
		bytes      int64
	}
	hits, seen := make([]*hit, len(names)), map[string]int{}
	for i, n := range names {
		if m := tabLabel.FindStringSubmatch(strings.TrimSpace(n)); m != nil {
			hits[i] = &hit{m[1], strings.ToLower(m[2]), parseSize(m[3], m[4])}
			seen[hits[i].mid]++
		}
	}
	out := []Tab{}
	for i, n := range names {
		t := Tab{Title: strings.TrimSpace(n), Browser: browser}
		low := strings.ToLower(n)
		// Ngôn ngữ khác Anh, Việt: chỉ tin khi nhiều tab có cùng cụm từ ở giữa, để
		// không hiểu nhầm trang có tên kiểu "Bộ cài - Bản mới - 100 MB".
		if h := hits[i]; h != nil && (strings.Contains(h.mid, "memory") || strings.Contains(h.mid, "bộ nhớ") || seen[h.mid] > 1) {
			t.Title, t.RAM = h.title, h.bytes
			t.High = strings.Contains(h.mid, "high") || strings.HasSuffix(h.mid, " cao")
		} else if strings.Contains(low, "inactive tab") || strings.Contains(low, "thẻ không hoạt động") {
			t.Asleep = true
			for _, k := range []string{"inactive tab", "thẻ không hoạt động"} {
				// Cắt trên chuỗi gốc theo rune: chữ hoa và thường tiếng Việt có thể khác số byte.
				if i := strings.Index(low, k); i > 0 && len(low) == len(t.Title) {
					t.Title = strings.TrimRight(t.Title[:i], " -–—")
				}
			}
		}
		if t.Title != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseSize(num, unit string) int64 {
	if i := strings.LastIndexAny(num, ".,"); i >= 0 {
		num = strings.NewReplacer(".", "", ",", "").Replace(num[:i]) + "." + num[i+1:]
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	for _, u := range []string{"B", "KB", "MB", "GB", "TB"} {
		if u == unit {
			break
		}
		v *= 1024
	}
	return int64(v)
}
