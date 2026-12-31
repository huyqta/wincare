//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"wincare/core"
)

// Đọc S.M.A.R.T. trực tiếp từ ổ cứng. Chỉ dùng lệnh truy vấn; không có lệnh ghi
// hay đổi cấu hình nào được gửi xuống ổ (xem core.AtaReads).

const (
	ioctlStorageQuery  = 0x2D1400
	ioctlDeviceNumber  = 0x2D1080
	ioctlDiskGeometry  = 0x0700A0
	ioctlAtaPass       = 0x04D02C
	ioctlScsiPass      = 0x04D004
	busATA, busUSB     = 3, 7
	busSATA, busNVMe   = 11, 17
	busVirt, busVHD    = 14, 15
	maxPhysicalDisks   = 32
	tempHistoryMaxSize = 720
)

var busNames = map[uint32]string{1: "SCSI", 3: "ATA", 4: "FireWire", 7: "USB", 8: "RAID", 9: "iSCSI", 10: "SAS", 11: "SATA", 12: "SD", 13: "MMC", 14: "Ổ ảo", 15: "Ổ ảo VHD", 16: "Storage Spaces", 17: "NVMe", 19: "UFS"}

type tempPoint struct {
	T int64 `json:"t"`
	C int   `json:"c"`
}

type physDisk struct {
	Num      int         `json:"num"`
	Model    string      `json:"model"`
	Serial   string      `json:"serial"`
	Firmware string      `json:"firmware"`
	Bus      string      `json:"bus"`
	Bytes    uint64      `json:"bytes"`
	Letters  []string    `json:"letters"`
	Smart    *core.Smart `json:"smart"`
	Why      string      `json:"why,omitempty"` // lý do không đọc được S.M.A.R.T.
	NeedAdm  bool        `json:"needAdmin"`
	History  []tempPoint `json:"history"`
	First    *smartPoint `json:"first,omitempty"` // lần ghi nhận đầu tiên, để so sánh
}

func ioctl(h windows.Handle, code uint32, in, out []byte) (int, error) {
	var n uint32
	var ip *byte
	if len(in) > 0 {
		ip = &in[0]
	}
	err := windows.DeviceIoControl(h, code, ip, uint32(len(in)), &out[0], uint32(len(out)), &n, nil)
	return int(n), err
}

func openDevice(path string, access uint32) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(p, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
}

// lettersByDisk nối ổ C:, D: với ổ vật lý chứa nó.
func lettersByDisk() map[uint32][]string {
	out := map[uint32][]string{}
	for _, d := range drives() {
		h, err := openDevice(`\\.\`+d.Path[:2], 0)
		if err != nil {
			continue
		}
		b := make([]byte, 12)
		if n, err := ioctl(h, ioctlDeviceNumber, nil, b); err == nil && n >= 12 {
			num := binary.LittleEndian.Uint32(b[4:])
			out[num] = append(out[num], d.Path[:2])
		}
		windows.CloseHandle(h)
	}
	return out
}

func readSmart(num int, bus uint32) (*core.Smart, error) {
	path := fmt.Sprintf(`\\.\PhysicalDrive%d`, num)
	// NVMe: truy vấn thuộc tính không đòi quyền ghi, thử mở với quyền tối thiểu trước.
	if bus == busNVMe || bus == 8 {
		var last error
		for _, acc := range []uint32{0, windows.GENERIC_READ | windows.GENERIC_WRITE} {
			h, err := openDevice(path, acc)
			if err != nil {
				last = err
				continue
			}
			b := core.NvmePacket()
			n, err := ioctl(h, ioctlStorageQuery, b, b)
			windows.CloseHandle(h)
			if err == nil {
				var sm *core.Smart
				if sm, err = core.NvmeReply(b, n); err == nil {
					return sm, nil
				}
			}
			last = err
		}
		if bus == busNVMe {
			return nil, last
		}
	}
	if bus == busVirt || bus == busVHD || bus == 16 {
		return nil, errors.New("Ổ ảo không có S.M.A.R.T.")
	}
	// Windows đòi mở ổ kèm quyền ghi mới cho chuyển lệnh ATA, dù lệnh chỉ đọc.
	h, err := openDevice(path, windows.GENERIC_READ|windows.GENERIC_WRITE)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	viaATA := func(tf [7]byte) []byte {
		b := core.AtaPacket(tf)
		if n, err := ioctl(h, ioctlAtaPass, b, b); err != nil || n < core.AtaHeader+512 || b[46]&1 != 0 {
			return nil // bit 0 của thanh ghi trạng thái = ổ báo lỗi
		}
		return b[core.AtaHeader:]
	}
	viaSCSI := func(tf [7]byte) []byte {
		b := core.ScsiPacket(tf)
		if n, err := ioctl(h, ioctlScsiPass, b, b); err != nil || n < core.ScsiData+512 || b[2] != 0 {
			return nil
		}
		return b[core.ScsiData:]
	}
	ways := []func([7]byte) []byte{viaATA, viaSCSI}
	if bus == busUSB {
		ways = []func([7]byte) []byte{viaSCSI}
	}
	for _, send := range ways {
		if data := send(core.AtaReads[0]); data != nil {
			if s, err := core.ParseATA(data, send(core.AtaReads[1]), send(core.AtaReads[2])); err == nil {
				return s, nil
			}
		}
	}
	if bus == busUSB {
		return nil, errors.New("Hộp ổ USB này không chuyển lệnh S.M.A.R.T. theo chuẩn SAT")
	}
	return nil, errors.New("Ổ hoặc driver không trả lời lệnh S.M.A.R.T.")
}

var temps struct {
	sync.Mutex
	m map[string][]tempPoint
}

func physicalDisks() []physDisk {
	letters := lettersByDisk()
	found := make([]*physDisk, maxPhysicalDisks)
	var wg sync.WaitGroup
	for i := range maxPhysicalDisks {
		wg.Go(func() {
			defer guard(fmt.Sprintf("đọc ổ cứng %d", i))
			found[i] = physicalDisk(i, letters[uint32(i)])
		})
	}
	wg.Wait()
	out := []physDisk{}
	for _, d := range found {
		if d != nil {
			out = append(out, *d)
		}
	}
	return out
}

func physicalDisk(num int, letters []string) *physDisk {
	h, err := openDevice(fmt.Sprintf(`\\.\PhysicalDrive%d`, num), 0)
	if err != nil {
		return nil
	}
	d := &physDisk{Num: num, Letters: append([]string{}, letters...), History: []tempPoint{}}
	bus := uint32(0)
	b := make([]byte, 4096)
	if n, err := ioctl(h, ioctlStorageQuery, make([]byte, 12), b); err == nil && n >= 32 {
		str := func(off int) string {
			p := int(binary.LittleEndian.Uint32(b[off:]))
			if p == 0 || p >= n {
				return ""
			}
			s, _, _ := bytes.Cut(b[p:n], []byte{0})
			return strings.TrimSpace(strings.ToValidUTF8(string(s), ""))
		}
		d.Model = strings.TrimSpace(str(12) + " " + str(16))
		d.Firmware, d.Serial = str(20), str(24)
		bus = binary.LittleEndian.Uint32(b[28:])
	}
	if n, err := ioctl(h, ioctlDiskGeometry, nil, b); err == nil && n >= 32 {
		d.Bytes = binary.LittleEndian.Uint64(b[24:])
	}
	windows.CloseHandle(h)
	if d.Bus = busNames[bus]; d.Bus == "" {
		d.Bus = "Không rõ"
	}
	s, err := readSmart(num, bus)
	if err != nil {
		logOnce("ổ %d (%s, %s): %v", num, d.Bus, d.Model, err)
		d.Why = err.Error()
		if !isAdmin && errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			d.Why, d.NeedAdm = "Cần quyền quản trị để đọc S.M.A.R.T. của ổ này", true
		} else if _, sys := err.(windows.Errno); sys {
			d.Why = "Ổ hoặc driver không trả lời lệnh S.M.A.R.T. (" + err.Error() + ")"
		}
		return d
	}
	// IDENTIFY cho tên đầy đủ hơn chuỗi do driver hoặc hộp USB báo.
	for _, f := range []struct {
		dst *string
		src string
	}{{&d.Model, s.Model}, {&d.Serial, s.Serial}, {&d.Firmware, s.Firmware}} {
		if f.src != "" {
			*f.dst = f.src
		}
	}
	d.Smart = s
	logOnce("ổ %d (%s, %s, %v): %s, còn %d%%, %d °C, đã ghi %d TB", num, d.Bus, d.Model, d.Letters, s.Health, s.Life, s.Temp, s.Written/1e12)
	d.First = smartTrend(d)
	temps.Lock()
	defer temps.Unlock()
	key := d.Model + d.Serial
	if s.Temp > -200 {
		if temps.m == nil {
			temps.m = map[string][]tempPoint{}
		}
		l := append(temps.m[key], tempPoint{time.Now().UnixMilli(), s.Temp})
		if len(l) > tempHistoryMaxSize {
			l = l[1:]
		}
		temps.m[key] = l
	}
	d.History = append(d.History, temps.m[key]...)
	return d
}
