package core

import "testing"

func TestGroupProcs(t *testing.T) {
	br := `C:\Program Files\Brave\brave.exe`
	g := GroupProcs([]Proc{
		{PID: 10, Name: "brave.exe", Path: br, Cmd: `"brave.exe"`, Desc: "Brave Browser", RAM: 200, Window: true, Created: 1},
		{PID: 11, PPID: 10, Name: "brave.exe", Path: br, Cmd: `brave.exe --type=renderer --lang=vi`, Desc: "Brave Browser", RAM: 900, Created: 2},
		{PID: 12, PPID: 10, Name: "brave.exe", Path: br, Cmd: `brave.exe --type=renderer --extension-process --x`, RAM: 300, Created: 2},
		{PID: 13, PPID: 10, Name: "brave.exe", Path: br, Cmd: `brave.exe --type=gpu-process`, RAM: 100, Created: 2},
		{PID: 20, Name: "Zalo.exe", Path: `C:\Users\A\Zalo.exe`, RAM: 50, Window: true, Created: 1},
		{PID: 21, PPID: 20, Name: "msedgewebview2.exe", Path: `C:\Edge\msedgewebview2.exe`, RAM: 60, Created: 2},
		{PID: 22, PPID: 21, Name: "msedgewebview2.exe", Path: `C:\Edge\msedgewebview2.exe`, RAM: 70, Created: 3},
		{PID: 23, PPID: 30, Name: "msedgewebview2.exe", Path: `C:\Edge\msedgewebview2.exe`, RAM: 5, Created: 3}, // "cha" sinh sau
		{PID: 30, Name: "svchost.exe", Path: `C:\Windows\System32\svchost.exe`, RAM: 40, Services: []string{"SysMain"}, Created: 9},
		{PID: 31, Name: "svchost.exe", Path: `C:\Windows\System32\svchost.exe`, RAM: 30, Services: []string{"Dhcp", "Dnscache"}},
		{PID: 40, Name: "Memory Compression", RAM: 1000},
		{PID: 41, Name: "dwm.exe", Path: `c:\windows\System32\dwm.exe`, RAM: 20, Window: true},
		{PID: 42, Name: "node.exe", Path: `C:\node\node.exe`, RAM: 10},
	}, `C:\Windows`)
	want := map[string]struct {
		kind  string
		ram   int64
		count int
	}{"brave.exe": {"app", 1500, 4}, "Zalo.exe": {"app", 180, 3}, "Memory Compression": {"compressed", 1000, 1},
		"dwm.exe": {"windows", 20, 1}, "node.exe": {"background", 10, 1}, "msedgewebview2.exe": {"background", 5, 1}}
	svc := 0
	for _, x := range g {
		if x.Kind == "service" {
			svc++
			continue
		}
		if w := want[x.Exe]; w.kind != x.Kind || w.ram != x.RAM || w.count != x.Count {
			t.Errorf("%+v", x)
		}
		delete(want, x.Exe)
	}
	if svc != 2 || len(want) != 0 {
		t.Fatal(svc, want)
	}
	if b := g[0]; b.Name != "Brave Browser" || b.Parts[0].Role != "Trang web, tab" || b.Parts[1].Role != "Tiện ích mở rộng" || len(b.Parts) != 4 {
		t.Fatalf("%+v", b)
	}
}

func TestParseTabs(t *testing.T) {
	tabs := ParseTabs("Brave", []string{
		"YouTube - Memory usage - 512 MB",
		"Figma – Mức sử dụng bộ nhớ cao – 1,2 GB",
		"Bài viết - Trang 2 - Đang phát âm thanh – Mức sử dụng bộ nhớ – 88,5 MB",
		"Gmail – Thẻ không hoạt động – Đã giải phóng 175 MB",
		"Docs - Inactive tab - 90 MB freed up",
		"Bộ cài - Bản mới - 100 MB",
		"Trang trắng",
	})
	for i, w := range []Tab{{"YouTube", "Brave", 512 << 20, false, false}, {"Figma", "Brave", 1288490188, true, false}, {"Bài viết - Trang 2 - Đang phát âm thanh", "Brave", 92798976, false, false},
		{"Gmail", "Brave", 0, false, true}, {"Docs", "Brave", 0, false, true},
		{"Bộ cài - Bản mới - 100 MB", "Brave", 0, false, false}, {"Trang trắng", "Brave", 0, false, false}} {
		if tabs[i] != w {
			t.Errorf("%d: %+v", i, tabs[i])
		}
	}
	if x := ParseTabs("Chrome", []string{"A - Speichernutzung - 1.024 MB", "B - Speichernutzung - 3,5 MB"}); x[1].RAM != 3670016 || x[1].Title != "B" {
		t.Fatalf("%+v", x)
	}
}
