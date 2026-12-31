package core

import (
	"encoding/binary"
	"strings"
	"testing"
)

func nvme(f func(b []byte)) []byte {
	b := make([]byte, 512)
	binary.LittleEndian.PutUint16(b[1:], 273+41)
	b[3], b[4], b[5] = 100, 10, 6
	binary.LittleEndian.PutUint64(b[48:], 2_000_000) // 1,024 TB
	binary.LittleEndian.PutUint64(b[112:], 812)
	binary.LittleEndian.PutUint64(b[128:], 4312)
	if f != nil {
		f(b)
	}
	return b
}

func TestNVMe(t *testing.T) {
	s, err := ParseNVMe(nvme(nil))
	if err != nil || s.Health != "good" || s.Temp != 41 || s.Life != 94 || s.Hours != 4312 || s.Cycles != 812 || s.Written != 1_024_000_000_000 {
		t.Fatalf("%+v %v", s, err)
	}
	for want, f := range map[string]func(b []byte){
		"warn": func(b []byte) { b[5] = 86 }, // ổ thật còn 14%
		"bad":  func(b []byte) { b[0] = 8 },
	} {
		if s, _ := ParseNVMe(nvme(f)); s.Health != want || len(s.Reasons) != 1 {
			t.Fatalf("%s: %+v", want, s)
		}
	}
	// Đã nghiêm trọng thì cảnh báo nhẹ hơn không được hạ mức.
	if s, _ := ParseNVMe(nvme(func(b []byte) { b[0], b[5] = 4, 120 })); s.Health != "bad" || s.Life != 0 || len(s.Reasons) != 2 {
		t.Fatalf("%+v", s)
	}
	if _, err := ParseNVMe(make([]byte, 512)); err == nil {
		t.Fatal("dữ liệu rỗng phải báo lỗi")
	}
}

func fix(b []byte) []byte {
	var s byte
	for _, x := range b[:511] {
		s += x
	}
	b[511] = -s
	return b
}

type at struct {
	id, flags, cur, worst, limit byte
	raw                          uint64
}

func ata(attrs ...at) (d, th []byte) {
	d, th = make([]byte, 512), make([]byte, 512)
	for i, a := range attrs {
		o := 2 + i*12
		d[o], d[o+1], d[o+3], d[o+4] = a.id, a.flags, a.cur, a.worst
		var r [8]byte
		binary.LittleEndian.PutUint64(r[:], a.raw)
		copy(d[o+5:o+11], r[:6])
		th[o], th[o+1] = a.id, a.limit
	}
	return fix(d), fix(th)
}

func identify(model string, rpm uint16) []byte {
	b := make([]byte, 512)
	m := []byte(model + strings.Repeat(" ", 40-len(model)))
	for i := 0; i < 40; i += 2 {
		b[54+i], b[55+i] = m[i+1], m[i]
	}
	binary.LittleEndian.PutUint16(b[217*2:], rpm)
	binary.LittleEndian.PutUint16(b[77*2:], 3<<1)
	return b
}

func TestATA(t *testing.T) {
	hdd := identify("WDC WD10EZEX-00BN5A0", 7200)
	d, th := ata(at{5, 1, 200, 200, 140, 0}, at{9, 0, 57, 57, 0, 31877}, at{0xC2, 0, 109, 98, 0, 0x2600000026}, at{0xF1, 0, 200, 200, 0, 1 << 31})
	s, err := ParseATA(d, th, hdd)
	if err != nil || s.Health != "good" || s.Model != "WDC WD10EZEX-00BN5A0" || s.RPM != 7200 || s.Hours != 31877 || s.Temp != 38 || s.Written != 1<<40 || s.Link != "SATA 6 Gb/s" {
		t.Fatalf("%+v %v", s, err)
	}
	d, th = ata(at{5, 1, 199, 199, 140, 8}, at{0xC5, 0, 200, 200, 0, 0})
	if s, _ = ParseATA(d, th, hdd); s.Health != "warn" || s.Attrs[0].Level != "warn" || s.Attrs[1].Level != "" {
		t.Fatalf("%+v", s)
	}
	d, th = ata(at{5, 1, 100, 100, 140, 2000}, at{0xC5, 0, 200, 200, 0, 3})
	if s, _ = ParseATA(d, th, hdd); s.Health != "bad" {
		t.Fatalf("%+v", s)
	}
	d, th = ata(at{0xB1, 0x13, 8, 8, 0, 900}, at{0xF1, 0, 99, 99, 0, 2048})
	if s, _ = ParseATA(d, th, identify("Samsung SSD 860 EVO", 1)); s.Life != 8 || s.Health != "warn" || s.Written != 1<<20 {
		t.Fatalf("%+v", s)
	}
	// Hãng lạ: không đoán đơn vị dữ liệu đã ghi.
	if s, _ = ParseATA(d, nil, identify("FOO SSD", 1)); s.Written != -1 || s.Life != -1 {
		t.Fatalf("%+v", s)
	}
	d[100]++
	if _, err := ParseATA(d, th, hdd); err == nil {
		t.Fatal("sai checksum phải báo lỗi")
	}
}

// Chỉ các lệnh đọc mới được gửi xuống ổ.
func TestPacketsAreReadOnly(t *testing.T) {
	for _, tf := range AtaReads {
		if !(tf[6] == 0xEC || tf[6] == 0xB0 && (tf[0] == 0xD0 || tf[0] == 0xD1) && tf[3] == 0x4F && tf[4] == 0xC2) {
			t.Fatalf("% X", tf)
		}
		if a := AtaPacket(tf); a[46] != tf[6] || len(a) != 560 {
			t.Fatal("ATA")
		}
		if c := ScsiPacket(tf); c[36] != 0xA1 || c[45] != tf[6] || c[8] != 1 {
			t.Fatal("SCSI")
		}
	}
}

// Lỗi thật đã gặp: đọc nhầm vị trí DataOffset nên mọi ổ NVMe đều không hiện.
func TestNvmeReply(t *testing.T) {
	b := NvmePacket()
	binary.LittleEndian.PutUint32(b[0:], 48)
	binary.LittleEndian.PutUint32(b[4:], 48)
	copy(b[NvmeData:], nvme(nil))
	s, err := NvmeReply(b, NvmeData+512)
	if err != nil || s.Temp != 41 {
		t.Fatalf("%+v %v", s, err)
	}
	binary.LittleEndian.PutUint32(b[24:], 0)
	if s, err := NvmeReply(b, NvmeData+512); err == nil || s != nil {
		t.Fatal("gói hỏng phải báo lỗi, không trả nil im lặng")
	}
	if _, err := NvmeReply(b, 8); err == nil {
		t.Fatal("gói ngắn")
	}
}
