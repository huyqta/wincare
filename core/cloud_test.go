package core

import "testing"

func TestIsCloudDrive(t *testing.T) {
	for _, c := range []struct {
		label                  string
		sys, disk, mount, want bool
	}{
		{"Google Drive", false, true, true, true}, // máy thật: driver trả lời như ổ cứng
		{"", false, false, false, true},           // người dùng đã đổi tên ổ
		{"DATA", false, true, true, false},
		{"", true, true, true, false},
		{"Storage", false, false, true, false}, // Storage Spaces, ổ động: không vội kết luận
	} {
		if got := IsCloudDrive(c.label, c.sys, c.disk, c.mount); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
