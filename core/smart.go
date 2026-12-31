package core

import (
	"encoding/binary"
	"fmt"
	"strings"
)

// Giải mã S.M.A.R.T. Phần này không gọi Windows nên kiểm thử được bằng dữ liệu
// mẫu. Mọi lệnh gửi xuống ổ đều là lệnh ĐỌC.

type Attr struct {
	ID      int    `json:"id"`
	Name    string `json:"name"`
	Current int    `json:"current"` // -1 = không áp dụng (NVMe)
	Worst   int    `json:"worst"`
	Limit   int    `json:"limit"`
	Raw     string `json:"raw"`
	Level   string `json:"level"` // "" | warn | bad
}

type Smart struct {
	Kind     string   `json:"kind"`   // NVMe | ATA
	Health   string   `json:"health"` // good | warn | bad
	Life     int      `json:"life"`   // % tuổi thọ còn lại, -1 = không rõ
	Reasons  []string `json:"reasons"`
	Temp     int      `json:"temp"` // -1000 = không rõ
	Temps    []int    `json:"temps,omitempty"`
	Hours    int64    `json:"hours"`      // -1 = không rõ
	Cycles   int64    `json:"cycles"`     // số lần bật
	Read     int64    `json:"read"`       // byte, -1 = không rõ
	Written  int64    `json:"written"`    // byte, -1 = không rõ
	Unsafe   int64    `json:"unsafeOffs"` // mất điện đột ngột
	Bad      int64    `json:"bad"`        // sector hỏng (ATA) hoặc lỗi toàn vẹn (NVMe)
	Attrs    []Attr   `json:"attrs"`
	Model    string   `json:"model,omitempty"`
	Serial   string   `json:"serial,omitempty"`
	Firmware string   `json:"firmware,omitempty"`
	RPM      int      `json:"rpm"` // 1 = SSD, 0 = không rõ
	Link     string   `json:"link,omitempty"`
	Features []string `json:"features"`
}

func (s *Smart) flag(level, reason string) {
	if level == "bad" || s.Health != "bad" {
		s.Health = level
	}
	s.Reasons = append(s.Reasons, reason)
}

// LifeWarn cao hơn mức 10% của CrystalDiskInfo để còn thời gian mua và chuyển ổ.
const LifeWarn = 20

func lifeText(life int) string {
	if life <= 5 {
		return fmt.Sprintf("Tuổi thọ ghi còn khoảng %d%%, nên thay ổ ngay", life)
	}
	return fmt.Sprintf("Tuổi thọ ghi còn khoảng %d%%, nên lên kế hoạch thay ổ", life)
}

func newSmart(kind string) *Smart {
	return &Smart{Kind: kind, Health: "good", Life: -1, Temp: -1000, Hours: -1, Cycles: -1, Read: -1, Written: -1, Unsafe: -1,
		Reasons: []string{}, Attrs: []Attr{}, Features: []string{}}
}

// u128 đọc số 128 bit; phần cao gần như luôn bằng 0 nên chỉ cần chặn tràn.
func u128(b []byte) int64 {
	lo, hi := binary.LittleEndian.Uint64(b), binary.LittleEndian.Uint64(b[8:])
	if hi != 0 || lo > 1<<62 {
		return 1 << 62
	}
	return int64(lo)
}

func mulCap(a, b int64) int64 {
	if a > (1<<62)/b {
		return 1 << 62
	}
	return a * b
}

// ParseNVMe đọc trang log 02h (SMART / Health Information), 512 byte.
func ParseNVMe(b []byte) (*Smart, error) {
	if len(b) < 512 {
		return nil, fmt.Errorf("dữ liệu NVMe thiếu")
	}
	kelvin := int(binary.LittleEndian.Uint16(b[1:]))
	if kelvin == 0 && u128(b[128:]) == 0 && b[3] == 0 {
		return nil, fmt.Errorf("ổ trả về dữ liệu rỗng")
	}
	s := newSmart("NVMe")
	if kelvin > 0 {
		s.Temp = kelvin - 273
	}
	for i := range 8 {
		if k := int(binary.LittleEndian.Uint16(b[200+i*2:])); k > 0 {
			s.Temps = append(s.Temps, k-273)
		}
	}
	warn, spare, limit, used := b[0], int(b[3]), int(b[4]), int(b[5])
	s.Life = max(0, 100-used)
	// Đơn vị dữ liệu NVMe = 1000 khối 512 byte.
	s.Read, s.Written = mulCap(u128(b[32:]), 512000), mulCap(u128(b[48:]), 512000)
	s.Cycles, s.Hours, s.Unsafe = u128(b[112:]), u128(b[128:]), u128(b[144:])
	media, logs := u128(b[160:]), u128(b[176:])
	s.Bad = media

	for bit, why := range []string{"Vùng dự phòng xuống dưới ngưỡng an toàn", "Nhiệt độ vượt ngưỡng của nhà sản xuất",
		"Độ tin cậy suy giảm do nhiều lỗi", "Ổ đã chuyển sang chế độ chỉ đọc", "Tụ dự phòng của ổ bị hỏng"} {
		if warn&(1<<bit) != 0 {
			if bit == 1 {
				s.flag("warn", why)
			} else {
				s.flag("bad", why)
			}
		}
	}
	spareLevel, lifeLevel, mediaLevel := "", "", ""
	if limit > 0 && limit <= 100 && spare < limit {
		spareLevel = "bad"
		if warn&1 == 0 {
			s.flag("bad", fmt.Sprintf("Vùng dự phòng còn %d%%, dưới ngưỡng %d%%", spare, limit))
		}
	}
	if s.Life <= LifeWarn {
		lifeLevel = "warn"
		s.flag("warn", lifeText(s.Life))
	}
	if media > 0 {
		mediaLevel = "warn"
		s.flag("warn", fmt.Sprintf("%d lỗi toàn vẹn dữ liệu", media))
	}
	add := func(id int, name, raw, level string) {
		s.Attrs = append(s.Attrs, Attr{id, name, -1, -1, -1, raw, level})
	}
	n := func(v int64) string { return fmt.Sprint(v) }
	wl := ""
	if warn != 0 {
		wl = s.Health
	}
	add(1, "Cảnh báo nghiêm trọng", fmt.Sprintf("0x%02X", warn), wl)
	add(2, "Nhiệt độ", fmt.Sprintf("%d °C", kelvin-273), "")
	add(3, "Vùng dự phòng còn lại", fmt.Sprintf("%d%%", spare), spareLevel)
	add(4, "Ngưỡng vùng dự phòng", fmt.Sprintf("%d%%", limit), "")
	add(5, "Tuổi thọ đã dùng", fmt.Sprintf("%d%%", used), lifeLevel)
	add(6, "Đơn vị dữ liệu đã đọc", n(u128(b[32:])), "")
	add(7, "Đơn vị dữ liệu đã ghi", n(u128(b[48:])), "")
	add(8, "Lệnh đọc từ máy", n(u128(b[64:])), "")
	add(9, "Lệnh ghi từ máy", n(u128(b[80:])), "")
	add(10, "Thời gian bận (phút)", n(u128(b[96:])), "")
	add(11, "Số lần bật", n(s.Cycles), "")
	add(12, "Số giờ hoạt động", n(s.Hours), "")
	add(13, "Tắt nguồn không an toàn", n(s.Unsafe), "")
	add(14, "Lỗi toàn vẹn dữ liệu", n(media), mediaLevel)
	add(15, "Mục trong nhật ký lỗi", n(logs), "")
	add(16, "Phút vượt nhiệt độ cảnh báo", n(int64(binary.LittleEndian.Uint32(b[192:]))), "")
	add(17, "Phút vượt nhiệt độ nguy hiểm", n(int64(binary.LittleEndian.Uint32(b[196:]))), "")
	return s, nil
}

var attrNames = map[int]string{
	0x01: "Tỷ lệ lỗi đọc", 0x02: "Hiệu suất truyền", 0x03: "Thời gian quay lên", 0x04: "Số lần khởi động/dừng",
	0x05: "Sector đã thay thế", 0x07: "Tỷ lệ lỗi tìm vị trí", 0x08: "Hiệu suất tìm vị trí", 0x09: "Số giờ hoạt động",
	0x0A: "Số lần thử quay lại", 0x0B: "Số lần hiệu chuẩn lại", 0x0C: "Số lần bật", 0x16: "Mức khí heli",
	0xAA: "Khối dự phòng còn lại", 0xAB: "Lỗi ghi flash", 0xAC: "Lỗi xóa flash", 0xAD: "Cân bằng hao mòn", 0xAE: "Mất điện đột ngột",
	0xB1: "Chênh lệch hao mòn", 0xB3: "Khối dự phòng đã dùng", 0xB4: "Khối dự phòng chưa dùng", 0xB5: "Lỗi ghi flash", 0xB6: "Lỗi xóa flash",
	0xB7: "Khối lỗi khi chạy", 0xB8: "Lỗi đầu cuối", 0xBB: "Lỗi không sửa được đã báo", 0xBC: "Lệnh quá thời gian", 0xBD: "Ghi khi đầu đọc quá cao",
	0xBE: "Nhiệt độ luồng khí", 0xBF: "Lỗi do rung lắc", 0xC0: "Thu đầu đọc khi mất điện", 0xC1: "Số lần nâng hạ đầu đọc", 0xC2: "Nhiệt độ",
	0xC3: "Lỗi được ECC sửa", 0xC4: "Số lần thay thế sector", 0xC5: "Sector đang chờ xử lý", 0xC6: "Sector không sửa được", 0xC7: "Lỗi CRC đường truyền (cáp)",
	0xC8: "Tỷ lệ lỗi ghi", 0xCA: "Tuổi thọ còn lại", 0xE7: "Tuổi thọ SSD còn lại", 0xE8: "Vùng dự phòng còn lại", 0xE9: "Chỉ số hao mòn flash",
	0xEA: "Dữ liệu ghi xuống flash", 0xF0: "Số giờ đầu đọc hoạt động", 0xF1: "Tổng dữ liệu máy đã ghi", 0xF2: "Tổng dữ liệu máy đã đọc", 0xFE: "Bảo vệ khi rơi",
}

// ataString: mỗi từ 16 bit trong IDENTIFY bị đảo hai byte.
func ataString(b []byte) string {
	o := make([]byte, len(b))
	for i := 0; i+1 < len(b); i += 2 {
		o[i], o[i+1] = b[i+1], b[i]
	}
	return strings.TrimSpace(strings.Trim(string(o), "\x00"))
}

func checksumOK(b []byte) bool {
	var s byte
	for _, x := range b[:512] {
		s += x
	}
	return s == 0
}

// ParseATA đọc SMART READ DATA, READ THRESHOLDS và IDENTIFY DEVICE.
// thr và id có thể nil khi ổ không trả lời hai lệnh đó.
func ParseATA(data, thr, id []byte) (*Smart, error) {
	if len(data) < 512 || !checksumOK(data) {
		return nil, fmt.Errorf("dữ liệu S.M.A.R.T. không hợp lệ")
	}
	s := newSmart("ATA")
	if len(id) >= 512 {
		w := func(i int) uint16 { return binary.LittleEndian.Uint16(id[i*2:]) }
		s.Serial, s.Firmware, s.Model = ataString(id[20:40]), ataString(id[46:54]), ataString(id[54:94])
		s.RPM = int(w(217))
		if s.RPM > 1 && s.RPM < 0x401 || s.RPM == 0xFFFF {
			s.RPM = 0
		}
		if g := w(77) >> 1 & 7; g >= 1 && g <= 3 {
			s.Link = "SATA " + []string{"1,5", "3", "6"}[g-1] + " Gb/s"
		}
		for _, f := range []struct {
			on   bool
			name string
		}{{w(82)&1 != 0, "S.M.A.R.T."}, {w(76)&(1<<8) != 0 && w(76) != 0xFFFF, "NCQ"}, {w(169)&1 != 0, "TRIM"}, {w(83)&(1<<3) != 0, "APM"}, {w(83)&(1<<10) != 0, "LBA 48 bit"}, {w(78)&(1<<8) != 0, "DevSleep"}} {
			if f.on {
				s.Features = append(s.Features, f.name)
			}
		}
	}
	model, ssd := strings.ToUpper(s.Model), s.RPM == 1
	limits := map[int]int{}
	if len(thr) >= 512 && checksumOK(thr) {
		for i := range 30 {
			e := thr[2+i*12:]
			limits[int(e[0])] = int(e[1])
		}
	}
	for i := range 30 {
		e := data[2+i*12 : 14+i*12]
		aid := int(e[0])
		if aid == 0 {
			continue
		}
		flags := binary.LittleEndian.Uint16(e[1:])
		cur, worst, limit := int(e[3]), int(e[4]), 0
		var raw int64
		for j := 5; j >= 0; j-- {
			raw = raw<<8 | int64(e[5+j])
		}
		if l, ok := limits[aid]; ok {
			limit = l
		}
		name := attrNames[aid]
		if name == "" {
			name = "Riêng của hãng"
		}
		level := ""
		// Quy tắc chuẩn: giá trị quy đổi chạm ngưỡng của hãng. Ngưỡng 0, 0xFE, 0xFF
		// không mang nghĩa; giá trị 0 hoặc trên 253 cũng không hợp lệ.
		if limit > 0 && limit < 0xFE && cur > 0 && cur <= 253 && cur <= limit {
			if flags&1 != 0 { // thuộc tính báo trước hỏng hóc
				level = "bad"
				s.flag("bad", fmt.Sprintf("%s xuống dưới ngưỡng của nhà sản xuất", name))
			} else {
				level = "warn"
				s.flag("warn", fmt.Sprintf("%s chạm ngưỡng của nhà sản xuất", name))
			}
		}
		low32 := raw & 0xFFFFFFFF
		switch aid {
		case 0x05, 0xC5, 0xC6:
			if low32 != 0xFFFFFFFF {
				s.Bad += low32
			}
			if low32 > 0 && low32 != 0xFFFFFFFF && !ssd && level == "" {
				level = "warn"
				s.flag("warn", fmt.Sprintf("%s: %d", name, low32))
			}
		case 0x09:
			if low32 < 300000 {
				s.Hours = low32
			} else if raw&0xFFFF > 0 {
				s.Hours = raw & 0xFFFF // một số hãng nhét thêm phút/giây vào phần cao
			}
		case 0x0C:
			s.Cycles = low32
		case 0xC0, 0xAE:
			if ssd {
				s.Unsafe = low32
			}
		case 0xC2, 0xBE:
			if t := int(raw & 0xFF); t > 0 && t < 100 && (aid == 0xC2 || s.Temp == -1000) {
				s.Temp = t
			}
		case 0xF1, 0xF2:
			// Đơn vị khác nhau theo hãng; chỉ quy đổi khi biết chắc.
			unit := int64(0)
			switch {
			case strings.Contains(model, "INTEL"):
				unit = 32 << 20
			case !ssd && s.RPM > 1, strings.Contains(model, "SAMSUNG"):
				unit = 512
			}
			if unit > 0 {
				if v := mulCap(raw, unit); aid == 0xF1 {
					s.Written = v
				} else {
					s.Read = v
				}
			}
		}
		if ssd && cur <= 100 {
			switch {
			case aid == 0xE7, aid == 0xCA, aid == 0xE9 && strings.Contains(model, "INTEL"), aid == 0xB1 && strings.Contains(model, "SAMSUNG"):
				s.Life = cur
				if cur <= LifeWarn && level == "" {
					level = "warn"
					s.flag("warn", lifeText(cur))
				}
			}
		}
		s.Attrs = append(s.Attrs, Attr{aid, name, cur, worst, limit, fmt.Sprint(raw), level})
	}
	if len(s.Attrs) == 0 {
		return nil, fmt.Errorf("ổ không có thuộc tính S.M.A.R.T.")
	}
	return s, nil
}

// ---------- Dựng gói lệnh (cấu trúc 64-bit của Windows) ----------

const (
	ataSmart    = 0xB0
	ataIdentify = 0xEC
)

// taskFile: Features, Count, LBA low, mid, high, Device, Command.
func taskFile(cmd, feature byte) [7]byte {
	if cmd == ataIdentify {
		return [7]byte{0, 1, 0, 0, 0, 0xA0, cmd}
	}
	return [7]byte{feature, 1, 1, 0x4F, 0xC2, 0xA0, cmd}
}

// AtaReads là ba lệnh đọc duy nhất được phép gửi: DATA, THRESHOLDS, IDENTIFY.
var AtaReads = [3][7]byte{taskFile(ataSmart, 0xD0), taskFile(ataSmart, 0xD1), taskFile(ataIdentify, 0)}

const (
	AtaHeader  = 48 // sizeof(ATA_PASS_THROUGH_EX) trên x64
	ScsiHeader = 56 // sizeof(SCSI_PASS_THROUGH) trên x64
	ScsiData   = ScsiHeader + 32
	NvmeData   = 8 + 40
)

func AtaPacket(tf [7]byte) []byte {
	b := make([]byte, AtaHeader+512)
	le := binary.LittleEndian
	le.PutUint16(b[0:], AtaHeader)
	le.PutUint16(b[2:], 1|2) // DRDY_REQUIRED | DATA_IN
	le.PutUint32(b[8:], 512)
	le.PutUint32(b[12:], 5) // giây
	le.PutUint64(b[24:], AtaHeader)
	copy(b[40:], tf[:])
	return b
}

// ScsiPacket bọc cùng lệnh trong ATA PASS-THROUGH (12), chuẩn SAT cho hộp ổ USB.
func ScsiPacket(tf [7]byte) []byte {
	b := make([]byte, ScsiData+512)
	le := binary.LittleEndian
	le.PutUint16(b[0:], ScsiHeader)
	b[6], b[7], b[8] = 12, 24, 1 // độ dài CDB, vùng sense, chiều đọc
	le.PutUint32(b[12:], 512)
	le.PutUint32(b[16:], 5)
	le.PutUint64(b[24:], ScsiData)
	le.PutUint32(b[32:], ScsiHeader)
	copy(b[36:], []byte{0xA1, 4 << 1, 0x0E, tf[0], tf[1], tf[2], tf[3], tf[4], tf[5], tf[6]})
	return b
}

func NvmePacket() []byte {
	b := make([]byte, NvmeData+4096)
	for i, v := range []uint32{50, 0, 3, 2, 2, 0, 40, 512} {
		// PropertyId, QueryType, ProtocolType, DataType, trang log, sub, offset, độ dài
		binary.LittleEndian.PutUint32(b[i*4:], v)
	}
	return b
}

// NvmeReply tìm log SMART trong câu trả lời của IOCTL_STORAGE_QUERY_PROPERTY.
// Bố cục: Version, Size (8 byte), rồi STORAGE_PROTOCOL_SPECIFIC_DATA gồm
// ProtocolType, DataType, RequestValue, SubValue, DataOffset (byte 24), DataLength.
// DataOffset tính từ đầu STORAGE_PROTOCOL_SPECIFIC_DATA, tức từ byte 8.
func NvmeReply(b []byte, n int) (*Smart, error) {
	if n < NvmeData || n > len(b) {
		return nil, fmt.Errorf("ổ trả lời thiếu dữ liệu (%d byte)", n)
	}
	off := 8 + int(binary.LittleEndian.Uint32(b[24:]))
	size := int(binary.LittleEndian.Uint32(b[28:]))
	if off < NvmeData || size < 512 || off+512 > len(b) {
		return nil, fmt.Errorf("ổ trả lời sai định dạng (vị trí %d, dài %d)", off, size)
	}
	return ParseNVMe(b[off:])
}
