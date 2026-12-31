package core

import (
	"cmp"
	"slices"
	"strings"
)

// PnpNode là một mục trong cây thiết bị của Windows. Một thiết bị thật (ví dụ
// tai nghe) thường gồm nhiều mục, gom lại bằng ContainerID.
type PnpNode struct {
	ID, Name, BusName, Class, Maker, Container string
	Present                                    bool
	Connected                                  *bool // chỉ Bluetooth có
	Problem                                    uint32
	Arrived, Removed                           int64 // mili giây, 0 = không rõ
}

type Device struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Link    string `json:"link"` // USB | Bluetooth | Màn hình | Khác
	Maker   string `json:"maker,omitempty"`
	Active  bool   `json:"active"`
	Last    int64  `json:"last"` // lần cuối kết nối hoặc rút ra
	Problem uint32 `json:"problem,omitempty"`
}

const internalContainer = "{00000000-0000-0000-ffff-ffffffffffff}"

// Loại thiết bị, xếp theo độ đặc trưng: tai nghe có cả Bluetooth lẫn bàn phím ảo
// thì phải hiện là "Âm thanh".
var kinds = []struct{ class, kind string }{
	{"printer", "Máy in"}, {"camera", "Camera"}, {"image", "Camera, máy quét"}, {"wpd", "Điện thoại, máy ảnh"}, {"diskdrive", "Ổ lưu trữ"}, {"cdrom", "Ổ đĩa quang"},
	{"monitor", "Màn hình"}, {"audioendpoint", "Âm thanh"}, {"media", "Âm thanh"}, {"net", "Mạng"}, {"xnacomposite", "Tay cầm"}, {"xboxcomposite", "Tay cầm"},
	{"smartcardreader", "Đầu đọc thẻ"}, {"biometric", "Vân tay, khuôn mặt"}, {"ports", "Cổng nối tiếp"}, {"mouse", "Chuột"}, {"keyboard", "Bàn phím"}, {"bluetooth", "Bluetooth"}, {"hidclass", "Thiết bị điều khiển"},
}

func bus(id string) string {
	b, _, _ := strings.Cut(strings.ToUpper(id), `\`)
	return b
}

// GroupDevices gom các mục thành thiết bị ngoại vi mà người dùng nhận ra được.
func GroupDevices(nodes []PnpNode) []Device {
	groups := map[string][]PnpNode{}
	for _, n := range nodes {
		up := strings.ToUpper(n.ID)
		switch bus(n.ID) {
		case "USB", "USBSTOR", "BTHENUM", "BTHLE", "BTHLEDEVICE", "HID", "DISPLAY", "SWD", "WPDBUSENUMROOT":
		default:
			continue
		}
		if n.Container == "" || strings.EqualFold(n.Container, internalContainer) || strings.Contains(up, "ROOT_HUB") {
			continue
		}
		k := strings.ToLower(n.Container)
		groups[k] = append(groups[k], n)
	}
	out := []Device{}
	for _, g := range groups {
		if d, ok := oneDevice(g); ok {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b Device) int {
		if a.Active != b.Active {
			if a.Active {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Last, a.Last), strings.Compare(a.Name, b.Name))
	})
	return out
}

func oneDevice(g []PnpNode) (Device, bool) {
	d := Device{Link: "Khác"}
	classes := map[string]bool{}
	var bt *bool
	present, real, best := false, false, -1
	for _, n := range g {
		up, b := strings.ToUpper(n.ID), bus(n.ID)
		classes[strings.ToLower(n.Class)] = true
		isBT := (b == "BTHENUM" || b == "BTHLE") && strings.Contains(up, `\DEV_`)
		score := 0
		name := n.Name
		switch {
		case isBT:
			d.Link, score, real = "Bluetooth", 6, true
			if n.Connected != nil && (bt == nil || *n.Connected) {
				bt = n.Connected
			}
		case b == "DISPLAY":
			score, real = 5, true
			if d.Link == "Khác" {
				d.Link = "Màn hình"
			}
		case b == "USB" && !strings.Contains(up, "&MI_"):
			score, real = 3, true
			if n.BusName != "" { // tên do chính thiết bị khai báo, rõ hơn "USB Composite Device"
				name, score = n.BusName, 4
			}
			if d.Link != "Bluetooth" {
				d.Link = "USB"
			}
		case b == "USBSTOR":
			score, real = 5, true
			d.Link = "USB"
		case b == "SWD" && strings.EqualFold(n.Class, "Printer"):
			score, real = 5, true
		}
		if name != "" && score > best {
			d.Name, best = name, score
		}
		if n.Maker != "" && !strings.HasPrefix(n.Maker, "(") && d.Maker == "" {
			d.Maker = n.Maker
		}
		present = present || n.Present
		if n.Present && n.Problem != 0 && n.Problem != 45 {
			d.Problem = n.Problem
		}
		d.Last = max(d.Last, n.Arrived, n.Removed)
	}
	// Hub USB thuần túy không phải thứ người dùng quan tâm.
	if !real || d.Name == "" || len(classes) == 1 && classes["usb"] && strings.Contains(strings.ToLower(d.Name), "hub") {
		return d, false
	}
	d.Active = present
	if d.Link == "Bluetooth" && bt != nil {
		d.Active = *bt // đã ghép đôi thì Windows luôn báo "có mặt", phải xem cờ kết nối
	}
	d.Kind = "Khác"
	for _, k := range kinds {
		if classes[k.class] {
			d.Kind = k.kind
			break
		}
	}
	return d, true
}
