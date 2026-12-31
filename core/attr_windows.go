package core

import (
	"io/fs"
	"syscall"
	"time"
)

// newestTime lấy mốc mới hơn giữa ngày sửa và ngày tạo. File vừa giải nén
// thường giữ ngày sửa rất cũ, nếu chỉ nhìn ngày sửa sẽ xóa nhầm file đang dùng.
func newestTime(i fs.FileInfo) time.Time {
	m := i.ModTime()
	if d, ok := i.Sys().(*syscall.Win32FileAttributeData); ok {
		if c := time.Unix(0, d.CreationTime.Nanoseconds()); c.After(m) {
			return c
		}
	}
	return m
}

func onDisk(i fs.FileInfo) bool {
	const offline, recallOnAccess = 0x1000, 0x400000
	d, ok := i.Sys().(*syscall.Win32FileAttributeData)
	return !ok || d.FileAttributes&(offline|recallOnAccess) == 0
}
