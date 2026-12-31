//go:build windows

package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"

	"wincare/core"
)

type service struct {
	Name     string `json:"name"`
	Display  string `json:"display"`
	Desc     string `json:"desc"`
	Path     string `json:"path"`
	Start    string `json:"start"` // auto | delayed | manual | disabled
	Running  bool   `json:"running"`
	PID      uint32 `json:"pid"`
	ThirdP   bool   `json:"third"`
	Missing  bool   `json:"missing"`
	Editable bool   `json:"editable"`
	Suggest  string `json:"suggest,omitempty"`
	Keep     string `json:"keep"` // must | keep | maybe | off | app | unknown
	Group    string `json:"group"`
	What     string `json:"what"`
	When     string `json:"when"`
}

// Bên thứ ba (theo đường dẫn) nhưng không nên đụng: bảo mật và Office.
func isProtected(name, exe string) bool {
	switch strings.ToLower(name) {
	case "windefend", "wdnissvc", "mdcoresvc", "sense", "clicktorunsvc":
		return true
	}
	return strings.Contains(strings.ToLower(exe), `\windows defender`)
}

func toU32(s string) (uint32, bool, error) {
	switch s {
	case "auto":
		return mgr.StartAutomatic, false, nil
	case "delayed":
		return mgr.StartAutomatic, true, nil
	case "manual":
		return mgr.StartManual, false, nil
	case "disabled":
		return mgr.StartDisabled, false, nil
	}
	return 0, false, errors.New("Kiểu khởi động không hợp lệ")
}

func fromU32(v uint32, delayed bool) string {
	switch {
	case v == mgr.StartAutomatic && delayed:
		return "delayed"
	case v == mgr.StartAutomatic:
		return "auto"
	case v == mgr.StartDisabled:
		return "disabled"
	}
	return "manual"
}

// Mở SCM với quyền tối thiểu để người dùng thường vẫn xem được danh sách.
func openSCM() (windows.Handle, error) {
	return windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT|windows.SC_MANAGER_ENUMERATE_SERVICE)
}

func services() ([]service, error) {
	scm, err := openSCM()
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(scm)
	var need, count uint32
	buf := make([]byte, 256<<10)
	for {
		err = windows.EnumServicesStatusEx(scm, windows.SC_ENUM_PROCESS_INFO, windows.SERVICE_WIN32,
			windows.SERVICE_STATE_ALL, &buf[0], uint32(len(buf)), &need, &count, nil, nil)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ERROR_MORE_DATA) {
			return nil, err
		}
		buf = make([]byte, len(buf)+int(need))
	}
	out := []service{}
	for _, e := range unsafe.Slice((*windows.ENUM_SERVICE_STATUS_PROCESS)(unsafe.Pointer(&buf[0])), count) {
		if e.ServiceStatusProcess.ServiceType&0x80 != 0 {
			continue // bản sao theo từng phiên đăng nhập, Windows tự tạo lại
		}
		name := windows.UTF16PtrToString(e.ServiceName)
		s := service{Name: name, Display: windows.UTF16PtrToString(e.DisplayName),
			Running: e.ServiceStatusProcess.CurrentState == windows.SERVICE_RUNNING, PID: e.ServiceStatusProcess.ProcessId}
		if s.Display == "" {
			s.Display = name
		}
		h, err := windows.OpenService(scm, e.ServiceName, windows.SERVICE_QUERY_CONFIG)
		if err != nil {
			continue
		}
		bin, start, delayed, desc, err := svcConfig(h)
		windows.CloseServiceHandle(h)
		if err != nil {
			continue
		}
		s.Desc, s.Start = desc, fromU32(start, delayed)
		exe, state := findExe(bin)
		s.Path = exe
		s.Missing = state == core.ExeMissing
		s.ThirdP = state != core.ExeUnknown && !inside(exe, winDir) && !isProtected(name, exe)
		note, known := catalog[strings.ToLower(name)]
		switch {
		case known:
			s.Keep, s.Group, s.What, s.When = note.keep, note.group, note.what, note.when
			s.Editable = note.keep == "maybe" || note.keep == "off"
			// Gợi ý chuyển sang thủ công, không tắt hẳn: Windows vẫn tự bật được khi cần.
			if note.keep == "off" && s.Start != "disabled" && (s.Start != "manual" || s.Running) {
				s.Suggest = "manual"
			}
		case s.ThirdP:
			s.Keep, s.Group, s.What, s.Editable = "app", "Phần mềm cài thêm", desc, true
			s.When = "Cần nếu bạn còn dùng phần mềm này. Tắt có thể khiến nó không tự cập nhật hoặc không chạy"
		default:
			s.Keep, s.Group, s.What = "unknown", "Chưa phân loại", desc
			s.When = "WinCare chưa có đánh giá cho dịch vụ này, nên giữ nguyên"
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Display) < strings.ToLower(out[j].Display) })
	return out, nil
}

// svcConfig đọc cấu hình một dịch vụ. Không dùng mgr.Config vì hàm đó báo lỗi
// toàn bộ khi chỉ thiếu phần phụ (ví dụ mô tả nằm trong một DLL đã mất).
func svcConfig(h windows.Handle) (bin string, start uint32, delayed bool, desc string, err error) {
	buf := make([]uint64, 1024) // 8 KB là mức tối đa của API này
	size, need := uint32(len(buf)*8), uint32(0)
	c := (*windows.QUERY_SERVICE_CONFIG)(unsafe.Pointer(&buf[0]))
	if err = windows.QueryServiceConfig(h, c, size, &need); err != nil {
		return
	}
	bin, start = windows.UTF16PtrToString(c.BinaryPathName), c.StartType
	b := make([]uint64, 1024)
	if windows.QueryServiceConfig2(h, windows.SERVICE_CONFIG_DESCRIPTION, (*byte)(unsafe.Pointer(&b[0])), size, &need) == nil {
		if p := (*windows.SERVICE_DESCRIPTION)(unsafe.Pointer(&b[0])).Description; p != nil {
			desc = windows.UTF16PtrToString(p)
		}
	}
	d := make([]uint64, 1)
	if windows.QueryServiceConfig2(h, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&d[0])), 8, &need) == nil {
		delayed = (*windows.SERVICE_DELAYED_AUTO_START_INFO)(unsafe.Pointer(&d[0])).IsDelayedAutoStartUp != 0
	}
	return
}

func openSvc(name string, access uint32) (windows.Handle, func(), error) {
	scm, err := openSCM()
	if err != nil {
		return 0, nil, err
	}
	defer windows.CloseServiceHandle(scm)
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, nil, err
	}
	h, err := windows.OpenService(scm, n, access)
	if err != nil {
		return 0, nil, err
	}
	return h, func() { windows.CloseServiceHandle(h) }, nil
}

func setStart(name string, start uint32, delayed bool) error {
	h, done, err := openSvc(name, windows.SERVICE_CHANGE_CONFIG)
	if err != nil {
		return err
	}
	defer done()
	const keep = windows.SERVICE_NO_CHANGE
	if err := windows.ChangeServiceConfig(h, keep, start, keep, nil, nil, nil, nil, nil, nil, nil); err != nil {
		return err
	}
	if start != mgr.StartAutomatic {
		return nil
	}
	info := windows.SERVICE_DELAYED_AUTO_START_INFO{}
	if delayed {
		info.IsDelayedAutoStartUp = 1
	}
	// Kiểu khởi động chính đã áp dụng xong; cờ "trễ" chỉ là phần phụ nên nếu lỗi
	// thì không báo thất bại, danh sách tải lại sẽ hiện đúng trạng thái thật.
	_ = windows.ChangeServiceConfig2(h, windows.SERVICE_CONFIG_DELAYED_AUTO_START_INFO, (*byte)(unsafe.Pointer(&info)))
	return nil
}

func planService(name, start string, stop bool) ([]action, error) {
	if !isAdmin {
		return nil, errAdmin
	}
	v, delayed, err := toU32(start)
	if err != nil {
		return nil, err
	}
	list, err := services()
	if err != nil {
		return nil, err
	}
	for _, s := range list {
		if s.Name != name {
			continue
		}
		if !s.Editable {
			return nil, errors.New("Dịch vụ hệ thống này được khóa để tránh làm hỏng Windows")
		}
		var out []action
		where := `HKLM\SYSTEM\CurrentControlSet\Services\` + name
		if s.Start != start {
			old, oldDelay, _ := toU32(s.Start)
			out = append(out, action{Title: "Đổi kiểu khởi động dịch vụ " + s.Display, Where: where,
				Before: viStart[s.Start], After: viStart[start], run: func() error {
					return recorded(change{Kind: "service", Hive: "HKLM", Key: name, Start: old, Delay: oldDelay,
						Title: fmt.Sprintf("Dịch vụ %s: %s", s.Display, viStart[start])},
						func() error { return setStart(name, v, delayed) })
				}})
		}
		if stop && s.Running {
			out = append(out, action{Title: "Dừng dịch vụ " + s.Display, Where: s.Path, Before: "đang chạy", After: "đã dừng", run: func() error {
				h, done, err := openSvc(name, windows.SERVICE_STOP)
				if err != nil {
					return err
				}
				defer done()
				var st windows.SERVICE_STATUS
				if err := windows.ControlService(h, windows.SERVICE_CONTROL_STOP, &st); err != nil {
					return fmt.Errorf("Chưa dừng được ngay (%v). Kiểu khởi động mới áp dụng từ lần mở máy sau", err)
				}
				return nil
			}})
		}
		return out, nil
	}
	return nil, errors.New("Không tìm thấy dịch vụ")
}

var viStart = map[string]string{"auto": "tự động", "delayed": "tự động, trễ", "manual": "thủ công", "disabled": "tắt"}
