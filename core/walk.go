// Package core chứa logic thuần (không phụ thuộc API Windows) để dễ kiểm thử.
package core

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// walker duyệt cây thư mục song song. Số goroutine bị chặn bởi sem: còn chỗ
// thì tách nhánh con sang goroutine mới, hết chỗ thì tự đi tiếp nhánh đó.
type walker struct {
	ctx context.Context
	sem chan struct{}
	wg  sync.WaitGroup
	err func()
	// skip: thư mục không đi vào (có thể nil)
	skip func(path string) bool
}

type visitor struct {
	file func(path string, info fs.FileInfo)
	dir  func(path string, info fs.FileInfo) // có thể nil
	keep func(path string, unreadable bool)  // có thể nil: thứ sẽ KHÔNG bị xóa
	link func(path string, info fs.FileInfo) // có thể nil: symlink hoặc junction
}

func newWalker(ctx context.Context, onErr func()) *walker {
	if onErr == nil {
		onErr = func() {}
	}
	return &walker{ctx: ctx, sem: make(chan struct{}, 32), err: onErr}
}

func (w *walker) walk(path string, v visitor) {
	if w.ctx.Err() != nil || w.skip != nil && w.skip(path) {
		return
	}
	ents, err := os.ReadDir(path)
	if err != nil {
		w.err()
		if v.keep != nil {
			v.keep(path, true)
		}
	}
	for _, e := range ents {
		p := filepath.Join(path, e.Name())
		switch t := e.Type(); {
		case t == fs.ModeDir:
			// So sánh đúng bằng ModeDir: junction/symlink mang thêm cờ khác nên
			// không bao giờ bị đi vào (tránh xóa/đếm nhầm dữ liệu nơi khác).
			if v.dir != nil {
				if info, err := e.Info(); err == nil {
					v.dir(p, info)
				}
			}
			select {
			case w.sem <- struct{}{}:
				w.wg.Add(1)
				go func() {
					defer func() { <-w.sem; w.wg.Done() }()
					w.walk(p, v)
				}()
			default:
				w.walk(p, v)
			}
		case t.IsRegular():
			// Trên Windows Info() không tốn thêm lời gọi hệ thống.
			if info, err := e.Info(); err == nil {
				v.file(p, info)
			} else if v.keep != nil {
				v.keep(p, false)
			}
		default:
			if v.link != nil {
				// Readlink chỉ thành công với symlink và junction thật, nên thư mục
				// OneDrive (cũng là "file đặc biệt") không bị nhận nhầm là liên kết.
				if _, err := os.Readlink(p); err == nil {
					if info, err := e.Info(); err == nil {
						v.link(p, info)
						continue
					}
				}
			}
			if v.keep != nil {
				v.keep(p, false)
			}
		}
	}
}

// ---------- Dọn dẹp ----------

// Target là một thư mục được phép dọn.
type Target struct {
	Root     string
	Patterns []string      // glob theo tên file, rỗng = mọi file
	Flat     bool          // chỉ file nằm ngay trong Root
	MinAge   time.Duration // chỉ xóa thứ cũ hơn mốc này
	Links    bool          // xóa cả liên kết (chỉ bản thân liên kết, không phải đích)
}

type Stats struct {
	Bytes   int64 `json:"bytes"`
	Files   int64 `json:"files"`
	Skipped int64 `json:"skipped"`
}

func (t Target) match(path string, info fs.FileInfo, now time.Time) bool {
	if t.Flat && !strings.EqualFold(filepath.Dir(path), filepath.Clean(t.Root)) {
		return false
	}
	if t.MinAge > 0 && now.Sub(newestTime(info)) < t.MinAge {
		return false
	}
	if len(t.Patterns) == 0 {
		return true
	}
	name := strings.ToLower(info.Name())
	for _, p := range t.Patterns {
		if ok, _ := filepath.Match(p, name); ok {
			return true
		}
	}
	return false
}

// isRealDir: thư mục thật, không phải junction/symlink.
func isRealDir(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().Type() == fs.ModeDir
}

func ScanTarget(ctx context.Context, t Target) Stats {
	var b, n, s atomic.Int64
	if !isRealDir(t.Root) {
		return Stats{}
	}
	now := time.Now()
	w := newWalker(ctx, func() { s.Add(1) })
	w.walk(t.Root, visitor{file: func(p string, i fs.FileInfo) {
		if t.match(p, i, now) {
			b.Add(i.Size())
			n.Add(1)
		}
	}})
	w.wg.Wait()
	return Stats{b.Load(), n.Load(), s.Load()}
}
