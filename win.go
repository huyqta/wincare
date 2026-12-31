//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"encoding/base64"
	"encoding/binary"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"wincare/core"
)

var (
	advapi             = windows.NewLazySystemDLL("advapi32.dll")
	procRegSetValueEx  = advapi.NewProc("RegSetValueExW")
	user32             = windows.NewLazySystemDLL("user32.dll")
	procSendMsgTimeout = user32.NewProc("SendMessageTimeoutW")

	isAdmin = windows.GetCurrentProcessToken().IsElevated()
	sysDir  = func() string { d, _ := windows.GetSystemDirectory(); return d }()
	winDir  = func() string { d, _ := windows.GetWindowsDirectory(); return d }()
)

var errAdmin = errors.New("Cần quyền quản trị. Bấm “Mở lại với quyền quản trị” rồi thử lại")

const createNoWindow = 0x08000000

// powershell chạy script và đọc JSON trả về. Dùng đường dẫn tuyệt đối để không
// bị một powershell.exe giả trong PATH chen vào khi đang có quyền admin.
func powershell(script string, timeout time.Duration, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	script = "$ErrorActionPreference='SilentlyContinue';$ProgressPreference='SilentlyContinue';" +
		"[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false);" + script
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(sysDir, `WindowsPowerShell\v1.0\powershell.exe`),
		"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func shellRun(verb, file, args string) error {
	p := func(s string) *uint16 {
		if s == "" {
			return nil
		}
		u, _ := windows.UTF16PtrFromString(s)
		return u
	}
	return windows.ShellExecute(0, p(verb), p(file), p(args), nil, windows.SW_SHOWNORMAL)
}

// ---------- Registry ----------

var hives = map[string]registry.Key{"HKCU": registry.CURRENT_USER, "HKLM": registry.LOCAL_MACHINE}

// regValue giữ nguyên kiểu và byte gốc để khôi phục chính xác tuyệt đối.
type regValue struct {
	Name string `json:"name"`
	Type uint32 `json:"type"`
	Data []byte `json:"data"`
}

func readRaw(k registry.Key, name string) (regValue, error) {
	n, _, err := k.GetValue(name, nil)
	if err != nil {
		return regValue{}, err
	}
	buf := make([]byte, n)
	n, t, err := k.GetValue(name, buf)
	if err != nil {
		return regValue{}, err
	}
	return regValue{name, t, buf[:n]}, nil
}

func writeRaw(k registry.Key, v regValue) error {
	name, err := windows.UTF16PtrFromString(v.Name)
	if err != nil {
		return err
	}
	var p unsafe.Pointer
	if len(v.Data) > 0 {
		p = unsafe.Pointer(&v.Data[0])
	}
	r, _, _ := procRegSetValueEx.Call(uintptr(k), uintptr(unsafe.Pointer(name)), 0, uintptr(v.Type), uintptr(p), uintptr(len(v.Data)))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}

func accessErr(err error) error {
	if errors.Is(err, os.ErrPermission) && !isAdmin {
		return errAdmin
	}
	return err
}

// ---------- Tiện ích ----------

func expand(s string) string {
	if r, err := registry.ExpandString(s); err == nil {
		return r
	}
	return s
}

// statExe chỉ kết luận "mất file" khi ổ đĩa vẫn còn đó và Windows báo rõ là
// không tồn tại. Thiếu quyền hay ổ rời đang rút ra đều tính là "không rõ".
func statExe(p string) core.ExeState {
	_, err := os.Stat(p)
	switch {
	case err == nil:
		return core.ExeFound
	case !errors.Is(err, os.ErrNotExist):
		return core.ExeUnknown
	}
	root, _ := windows.UTF16PtrFromString(p[:2] + `\`)
	if windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return core.ExeUnknown
	}
	return core.ExeMissing
}

func findExe(cmd string) (string, core.ExeState) { return core.FindExe(expand(cmd), statExe) }

func inside(path, dir string) bool {
	return dir != "" && strings.HasPrefix(strings.ToLower(path), strings.ToLower(strings.TrimRight(dir, `\`))+`\`)
}

func broadcastEnv() {
	s, _ := windows.UTF16PtrFromString("Environment")
	var res uintptr
	procSendMsgTimeout.Call(0xffff, 0x1A, 0, uintptr(unsafe.Pointer(s)), 2, 1000, uintptr(unsafe.Pointer(&res)))
}

// rawText hiển thị một giá trị registry cho người đọc.
func rawText(v regValue) string {
	switch v.Type {
	case registry.SZ, registry.EXPAND_SZ, registry.MULTI_SZ:
		u := make([]uint16, len(v.Data)/2)
		for i := range u {
			if u[i] = binary.LittleEndian.Uint16(v.Data[i*2:]); u[i] == 0 && v.Type == registry.MULTI_SZ {
				u[i] = ' '
			}
		}
		return strings.TrimSpace(windows.UTF16ToString(u))
	case registry.DWORD:
		if len(v.Data) == 4 {
			return fmt.Sprint(binary.LittleEndian.Uint32(v.Data))
		}
	}
	return fmt.Sprintf("% X", v.Data)
}
