package core

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDupes(t *testing.T) {
	root := t.TempDir()
	put := func(rel string, b []byte) string {
		p := filepath.Join(root, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	big := bytes.Repeat([]byte("abcd"), 100_000) // 400 KB, qua cả bước băm toàn bộ
	mid := bytes.Clone(big)
	mid[200_000] = 'X' // cùng dung lượng, cùng đầu và cuối, khác ở giữa
	a, b := put("a/phim.mkv", big), put("b/copy.mkv", big)
	put("c/khac.mkv", mid)
	put("a/nho.txt", []byte("hello"))
	put("b/nho.txt", []byte("hello"))
	put("skip/phim.mkv", big)
	os.Link(a, filepath.Join(root, "lien-ket-cung.mkv"))
	var p DupProgress
	g, err := FindDupes(context.Background(), root, 100, func(p string) bool { return filepath.Base(p) == "skip" }, &p)
	if err != nil || len(g) != 1 || len(g[0].Files) != 2 || g[0].Waste() != 400_000 {
		t.Fatalf("%+v %v", g, err)
	}
	if g2, _ := FindDupes(context.Background(), root, 1, func(p string) bool { return filepath.Base(p) == "skip" }, &DupProgress{}); len(g2) != 2 {
		t.Fatalf("%+v", g2)
	}
	x, y := g[0].Files[0].Path, g[0].Files[1].Path
	if _, why := CheckDupes(g, []string{x, y}); why == "" {
		t.Fatal("cho xóa hết mọi bản!")
	}
	if _, why := CheckDupes(g, []string{x, "la"}); why == "" {
		t.Fatal("nhận file ngoài kết quả")
	}
	again, why := CheckDupes(g, []string{x})
	if why != "" || again() != "" {
		t.Fatal(why)
	}
	os.WriteFile(y, []byte("da doi"), 0o644)
	if again() == "" {
		t.Fatal("bản giữ lại đã đổi mà vẫn cho xóa")
	}
	_ = b
}

func TestLHM(t *testing.T) {
	js := `{"id":0,"Text":"Sensor","Value":"","Children":[{"Text":"PC","Value":"","Children":[
	{"Text":"ASUS B760","Value":"","Children":[{"Text":"Nuvoton NCT6798D","Value":"","Children":[
	 {"Text":"Fans","Value":"","Children":[{"Text":"Fan #1","Value":"1234 RPM","Children":[]},{"Text":"Fan #2","Value":"0 RPM","Children":[]}]},
	 {"Text":"Voltages","Value":"","Children":[{"Text":"+12V","Value":"12,096 V","Children":[]}]}]}]},
	{"Text":"Intel Core i5","Value":"","Children":[{"Text":"Temperatures","Value":"","Children":[{"Text":"CPU Package","Value":"45.5 °C","Children":[]},{"Text":"x","Value":"-","Children":[]}]}]}]}]}`
	s, err := ParseLHM([]byte(js))
	if err != nil || len(s) != 4 || s[0].Device != "Nuvoton NCT6798D" || s[0].Kind != "fan" || s[0].Value != 1234 || s[2].Value != 12.096 || s[3] != (Sensor{"Intel Core i5", "CPU Package", "temp", 45.5}) {
		t.Fatalf("%+v %v", s, err)
	}
	if _, err := ParseLHM([]byte(`{"Text":"x"}`)); err == nil {
		t.Fatal("rỗng phải báo lỗi")
	}
}

func TestGPUInstance(t *testing.T) {
	l, e, ok := GPUInstance("pid_1234_luid_0x00000000_0x0000D3B4_phys_0_eng_11_engtype_VideoDecode")
	if !ok || l != "0x00000000_0x0000d3b4" || e != "11" {
		t.Fatal(l, e, ok)
	}
	if l, e, ok := GPUInstance("luid_0x00000000_0x0000D3B4_phys_0"); !ok || l != "0x00000000_0x0000d3b4" || e != "" {
		t.Fatal(l, e)
	}
}

func TestGroupDevices(t *testing.T) {
	yes, no := true, false
	d := GroupDevices([]PnpNode{
		{ID: `USB\VID_046D&PID_C52B\5&1`, Name: "USB Composite Device", BusName: "USB Receiver", Class: "USB", Container: "{A}", Present: true, Arrived: 5},
		{ID: `HID\VID_046D&PID_C52B&MI_01\7`, Name: "HID-compliant mouse", Class: "Mouse", Container: "{a}", Present: true},
		{ID: `BTHENUM\DEV_AABB\8`, Name: "WH-1000XM4", Class: "Bluetooth", Container: "{B}", Present: true, Connected: &no, Arrived: 9},
		{ID: `SWD\MMDEVAPI\{0}`, Name: "Headphones", Class: "AudioEndpoint", Container: "{B}"},
		{ID: `BTHLE\DEV_CCDD\8`, Name: "MX Master 3", Class: "Bluetooth", Container: "{C}", Present: true, Connected: &yes},
		{ID: `USBSTOR\DISK&VEN_X\1`, Name: "Kingston DT", Class: "DiskDrive", Container: "{D}", Removed: 77},
		{ID: `USB\ROOT_HUB30\1`, Name: "USB Root Hub", Class: "USB", Container: "{E}", Present: true},
		{ID: `USB\VID_05E3&PID_0610\1`, Name: "Generic USB Hub", BusName: "USB2.1 Hub", Class: "USB", Container: "{F}", Present: true},
		{ID: `USB\VID_1&PID_2\1`, Name: "Webcam trong máy", Class: "Camera", Container: internalContainer, Present: true},
		{ID: `PCI\VEN_8086`, Name: "Chipset", Class: "System", Container: "{G}", Present: true},
	})
	var s []string
	for _, x := range d {
		s = append(s, x.Name+"|"+x.Kind+"|"+x.Link+"|"+map[bool]string{true: "on", false: "off"}[x.Active])
	}
	if got := strings.Join(s, "\n"); got != "USB Receiver|Chuột|USB|on\nMX Master 3|Bluetooth|Bluetooth|on\nKingston DT|Ổ lưu trữ|USB|off\nWH-1000XM4|Âm thanh|Bluetooth|off" {
		t.Fatal(got)
	}
}
