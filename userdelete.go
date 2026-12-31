//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"wincare/core"
)

// Xóa file, thư mục do người dùng tự chọn trong trang Dung lượng.

var procFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

func forbiddenDirs() []string {
	return []string{winDir, known(windows.FOLDERID_ProgramFiles), known(windows.FOLDERID_ProgramFilesX86), progData,
		filepath.Join(local, "WinCare")}
}

// finalPath hỏi Windows vị trí thật của file. Không dùng filepath.EvalSymlinks
// vì từ Go 1.23 hàm đó không còn đi theo junction.
func finalPath(p string) (string, error) {
	h, err := func() (windows.Handle, error) {
		u, err := windows.UTF16PtrFromString(p)
		if err != nil {
			return 0, err
		}
		return windows.CreateFile(u, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
			windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	}()
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || n == 0 || int(n) >= len(buf) {
		return "", errors.New("không đọc được đường dẫn thật")
	}
	return strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`), nil
}

func checkDeletable(p string) (string, error) {
	p = longPath(filepath.Clean(p))
	if _, err := os.Lstat(p); err != nil {
		return "", fmt.Errorf("%s: không còn ở đó", p)
	}
	// Kiểm tra cả đường dẫn thật, phòng khi đi vòng qua junction hay ổ subst.
	real, err := finalPath(p)
	if err != nil {
		return "", fmt.Errorf("%s: không xác định được vị trí thật", p)
	}
	for _, x := range []string{p, real} {
		if err := core.Deletable(x, protectedDirs(), forbiddenDirs()); err != nil {
			return "", fmt.Errorf("%s: %v", p, err)
		}
	}
	return p, nil
}

// cloudWarn nhắc khi mục sắp xóa đang được đồng bộ lên mây.
func cloudWarn(paths []string) (warn []string) {
	cloud := []string{os.Getenv("OneDrive")}
	for _, d := range drives() {
		if d.Cloud {
			cloud = append(cloud, d.Path)
		}
	}
	for _, c := range cloud {
		if slices.ContainsFunc(paths, func(p string) bool { return inside(p, c) }) {
			warn = append(warn, "Có mục nằm trong "+c+": xóa ở đây cũng xóa trên mây và trên các máy đang đồng bộ.")
		}
	}
	return
}

func planDelete(paths []string, recycle bool) ([]fileGroup, []string, error) {
	var clean, warn []string
	for _, p := range paths {
		c, err := checkDeletable(p)
		if err != nil {
			return nil, nil, err
		}
		if recycle {
			root, _ := windows.UTF16PtrFromString(c[:3])
			if windows.GetDriveType(root) != windows.DRIVE_FIXED {
				return nil, nil, fmt.Errorf("Ổ %s không có thùng rác. Hãy chọn xóa hẳn", c[:2])
			}
		}
		clean = append(clean, c)
	}
	warn = append(warn, cloudWarn(clean)...)
	var out []fileGroup
	for i, p := range clean {
		nested := false // đã chọn thư mục cha thì bỏ qua mục con để không liệt kê hai lần
		for j, q := range clean {
			nested = nested || i != j && (inside(p, q) || strings.EqualFold(p, q) && j < i)
		}
		if nested {
			continue
		}
		items, kept := core.ListPath(context.Background(), p)
		if kept > 0 {
			warn = append(warn, fmt.Sprintf("%s: có mục là liên kết hoặc không đọc được, sẽ được giữ lại cùng thư mục chứa nó.", p))
		}
		if len(items) > 0 {
			out = append(out, fileGroup{Name: filepath.Base(p), Root: p, base: filepath.Dir(p), items: items})
		}
	}
	return out, warn, nil
}

// shFileOp khớp SHFILEOPSTRUCTW trên Windows 64-bit.
type shFileOp struct {
	hwnd    uintptr
	fn      uint32
	from    *uint16
	to      *uint16
	flags   uint16
	aborted int32
	names   uintptr
	title   *uint16
}

// moveToRecycleBin: FOF_ALLOWUNDO là thùng rác. FOF_WANTNUKEWARNING buộc Windows
// hỏi lại nếu file quá lớn so với thùng rác, thay vì âm thầm xóa hẳn.
func moveToRecycleBin(p string) error {
	if len(p) >= 260 {
		return errors.New("đường dẫn quá dài cho thùng rác")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil {
		defer windows.CoUninitialize()
	}
	u, err := windows.UTF16FromString(p)
	if err != nil {
		return err
	}
	u = append(u, 0) // danh sách đường dẫn kết thúc bằng hai ký tự 0
	op := shFileOp{fn: 3, from: &u[0], flags: 0x40 | 0x10 | 0x4 | 0x400 | 0x4000}
	r, _, _ := procFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(u)
	if r != 0 || op.aborted != 0 {
		return errors.New("Windows không chuyển được vào thùng rác")
	}
	if _, err := os.Lstat(p); err == nil {
		return errors.New("đang được dùng hoặc không đủ quyền")
	}
	return nil
}

func recycleItems(items []core.Item) core.Result {
	var res core.Result
	for _, top := range core.Topmost(items) {
		if !core.Unchanged(context.Background(), top, items) {
			res.Skips = append(res.Skips, core.Skip{Path: top.Path, Reason: "đã thay đổi sau khi bạn duyệt"})
			continue
		}
		if err := moveToRecycleBin(top.Path); err != nil {
			res.Skips = append(res.Skips, core.Skip{Path: top.Path, Reason: err.Error()})
			continue
		}
		for _, it := range items {
			switch {
			case !strings.EqualFold(it.Path, top.Path) && !inside(it.Path, top.Path):
			case it.Dir:
				res.Dirs++
			default:
				res.Files++
				res.Bytes += it.Size
			}
		}
	}
	return res
}
