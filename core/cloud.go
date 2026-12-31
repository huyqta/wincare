package core

import "strings"

// IsCloudDrive nhận diện ổ do Google Drive, OneDrive, Dropbox... gắn vào máy.
// Không thể chỉ tin câu trả lời của driver: Google Drive tự nhận là ổ cố định và
// trả lời cả truy vấn số hiệu ổ đĩa. onDisk = Windows chỉ ra được vùng nằm trên
// ổ cứng thật; mounted = volume có đăng ký với bộ quản lý volume của Windows.
func IsCloudDrive(label string, system, onDisk, mounted bool) bool {
	if system {
		return false
	}
	l := strings.ToLower(label)
	for _, n := range []string{"google drive", "onedrive", "dropbox", "icloud", "pcloud", "mega drive", "box drive", "nextcloud"} {
		if strings.Contains(l, n) {
			return true
		}
	}
	return !onDisk && !mounted
}
