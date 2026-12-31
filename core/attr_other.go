//go:build !windows

package core

import (
	"io/fs"
	"time"
)

func newestTime(i fs.FileInfo) time.Time { return i.ModTime() }
func onDisk(fs.FileInfo) bool            { return true }
