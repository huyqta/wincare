package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Item là một file hoặc thư mục cụ thể mà người dùng sẽ duyệt.
type Item struct {
	Rel   string    // đường dẫn tương đối so với thư mục gốc
	Path  string    // đường dẫn thật
	Shown string    // tên hiển thị nếu khác Path (file trong thùng rác)
	Size  int64     // 0 với thư mục
	MTime time.Time // dùng để phát hiện file bị đổi sau khi duyệt
	Dir   bool
	Link  bool   // symlink hoặc junction: chỉ gỡ liên kết, không đụng tới đích
	After string // chỉ xóa khi đường dẫn tương đối này đã không còn
}

func (i Item) Display() string {
	if i.Shown != "" {
		return i.Shown
	}
	return i.Path
}

// ListTarget liệt kê CHÍNH XÁC những gì sẽ bị xóa, không thay đổi gì trên đĩa.
// Thư mục chỉ có mặt khi toàn bộ nội dung bên trong cũng nằm trong danh sách.
func ListTarget(ctx context.Context, t Target) []Item {
	items, _ := listTarget(ctx, t)
	return items
}

// listTarget trả thêm số mục trong cây sẽ được giữ lại.
func listTarget(ctx context.Context, t Target) ([]Item, int) {
	if !isRealDir(t.Root) {
		return nil, 1
	}
	kept := 0
	var mu sync.Mutex
	var files, dirs []Item
	blocked := map[string]bool{} // thư mục còn chứa thứ được giữ lại
	mark := func(d string) {
		kept++
		for len(d) >= len(t.Root) && !blocked[d] {
			blocked[d] = true
			d = filepath.Dir(d)
		}
	}
	item := func(p string, i fs.FileInfo) (Item, bool) {
		rel, err := filepath.Rel(t.Root, p)
		return Item{Rel: rel, Path: p, Size: i.Size(), MTime: i.ModTime()}, err == nil
	}
	now := time.Now()
	w := newWalker(ctx, nil)
	var link func(string, fs.FileInfo)
	if t.Links {
		link = func(p string, i fs.FileInfo) {
			it, ok := item(p, i)
			it.Link, it.Size = true, 0
			mu.Lock()
			defer mu.Unlock()
			if ok {
				files = append(files, it)
			}
		}
	}
	w.walk(filepath.Clean(t.Root), visitor{
		link: link,
		file: func(p string, i fs.FileInfo) {
			it, ok := item(p, i)
			hit := ok && t.match(p, i, now)
			mu.Lock()
			defer mu.Unlock()
			if hit {
				files = append(files, it)
			} else {
				mark(filepath.Dir(p))
			}
		},
		dir: func(p string, i fs.FileInfo) {
			it, ok := item(p, i)
			it.Dir, it.Size = true, 0
			mu.Lock()
			defer mu.Unlock()
			if ok && !t.Flat && len(t.Patterns) == 0 && now.Sub(newestTime(i)) >= t.MinAge {
				dirs = append(dirs, it)
			} else {
				mark(p)
			}
		},
		keep: func(p string, unreadable bool) {
			mu.Lock()
			defer mu.Unlock()
			if !unreadable {
				p = filepath.Dir(p)
			}
			mark(p)
		},
	})
	w.wg.Wait()
	for _, d := range dirs {
		if !blocked[d.Path] {
			files = append(files, d)
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, kept
}

// ListPath liệt kê một file hoặc thư mục do người dùng chọn, kèm chính nó.
// Rel tính từ thư mục cha. kept là số mục không xóa được: liên kết, không đọc được.
func ListPath(ctx context.Context, path string) (items []Item, kept int) {
	return ListTree(ctx, path, false)
}

// ListTree như ListPath, nhưng có thể liệt kê cả liên kết bên trong.
func ListTree(ctx context.Context, path string, links bool) (items []Item, kept int) {
	path = filepath.Clean(path)
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, 1
	}
	base := filepath.Base(path)
	self := Item{Rel: base, Path: path, MTime: fi.ModTime()}
	if fi.Mode().IsRegular() {
		self.Size = fi.Size()
		return []Item{self}, 0
	}
	if fi.Mode().Type() != fs.ModeDir {
		return nil, 1
	}
	in, kept := listTarget(ctx, Target{Root: path, Links: links})
	if kept == 0 {
		self.Dir = true
		items = append(items, self)
	}
	for _, it := range in {
		it.Rel = filepath.Join(base, it.Rel)
		items = append(items, it)
	}
	return items, kept
}

func dirKey(p string) string { return strings.TrimRight(p, `\/`) + string(filepath.Separator) }

// Topmost bỏ các mục đã nằm trong một thư mục khác của danh sách. Thư mục chỉ
// có mặt khi được duyệt trọn vẹn, nên chuyển nó đi là chuyển đúng phần đã duyệt.
func Topmost(items []Item) []Item {
	dirs := map[string]bool{}
	for _, it := range items {
		if it.Dir {
			dirs[it.Path] = true
		}
	}
	var out []Item
next:
	for _, it := range items {
		for p := filepath.Dir(it.Path); p != filepath.Dir(p); p = filepath.Dir(p) {
			if dirs[p] {
				continue next
			}
		}
		out = append(out, it)
	}
	return out
}

// Unchanged liệt kê lại một mục và so từng file với danh sách đã duyệt.
func Unchanged(ctx context.Context, top Item, approved []Item) bool {
	now, kept := ListPath(ctx, top.Path)
	want := map[string]Item{}
	for _, it := range approved {
		if it.Path == top.Path || strings.HasPrefix(it.Path, dirKey(top.Path)) {
			want[it.Path] = it
		}
	}
	if kept > 0 || len(now) != len(want) {
		return false
	}
	for _, n := range now {
		w, ok := want[n.Path]
		if !ok || w.Dir != n.Dir || (!n.Dir && (w.Size != n.Size || !w.MTime.Equal(n.MTime))) {
			return false
		}
	}
	return true
}

type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type Result struct {
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files"`
	Dirs  int64  `json:"dirs"`
	Skips []Skip `json:"skips"`
}

// DeleteItems chỉ xóa đúng các mục được truyền vào, không quét thêm gì. Trước
// mỗi lần xóa nó đối chiếu kích thước và ngày sửa với lúc duyệt; khác là bỏ qua.
// Mọi thao tác đi qua os.Root nên không thể thoát ra ngoài thư mục gốc.
func DeleteItems(ctx context.Context, rootPath string, items []Item) Result {
	var res Result
	if len(items) == 0 {
		return res
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil || !isRealDir(rootPath) {
		for _, it := range items {
			res.Skips = append(res.Skips, Skip{it.Display(), "không mở được thư mục gốc"})
		}
		if root != nil {
			root.Close()
		}
		return res
	}
	defer root.Close()

	var mu sync.Mutex
	do := func(it Item) {
		reason := removeOne(ctx, root, it)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case reason != "":
			res.Skips = append(res.Skips, Skip{it.Display(), reason})
		case it.Dir:
			res.Dirs++
		default:
			res.Files++
			res.Bytes += it.Size
		}
	}
	jobs := make(chan Item, 256)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for it := range jobs {
				do(it)
			}
		})
	}
	var dirs, last []Item
	for _, it := range items {
		switch {
		case it.Dir:
			dirs = append(dirs, it)
		case it.After != "":
			last = append(last, it)
		default:
			jobs <- it
		}
	}
	close(jobs)
	wg.Wait()
	// Thư mục sâu nhất trước. Remove không đệ quy: còn nội dung là không xóa.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i].Rel) > len(dirs[j].Rel) })
	for _, d := range append(dirs, last...) {
		do(d)
	}
	return res
}

func removeOne(ctx context.Context, root *os.Root, it Item) string {
	if ctx.Err() != nil {
		return "đã dừng"
	}
	fi, err := root.Lstat(it.Rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "không còn tồn tại"
	case err != nil:
		return "không đọc được"
	case it.Link && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) == 0,
		it.Dir && fi.Mode().Type() != fs.ModeDir,
		!it.Link && !it.Dir && (!fi.Mode().IsRegular() || fi.Size() != it.Size || !fi.ModTime().Equal(it.MTime)):
		return "đã thay đổi sau khi bạn duyệt"
	}
	if it.After != "" {
		if _, err := root.Lstat(it.After); !errors.Is(err, fs.ErrNotExist) {
			return "nội dung đi kèm còn được giữ lại"
		}
	}
	if err := root.Remove(it.Rel); err != nil {
		if it.Dir {
			return "thư mục còn nội dung hoặc đang được dùng"
		}
		return "đang được dùng hoặc không đủ quyền"
	}
	return ""
}

// Approved lọc bỏ các mục bị người dùng bỏ chọn. Bỏ chọn một thư mục là bỏ cả
// nội dung bên trong, và thư mục cha của mục được giữ cũng tự động được giữ.
func Approved(items []Item, excluded []string) []Item {
	if len(excluded) == 0 {
		return items
	}
	ex, parents := map[string]bool{}, map[string]bool{}
	up := func(p string) string {
		if i := strings.LastIndexAny(p, `\/`); i > 0 {
			return p[:i]
		}
		return ""
	}
	for _, e := range excluded {
		e = strings.TrimRight(e, `\/`)
		ex[e] = true
		for p := up(e); p != "" && !parents[p]; p = up(p) {
			parents[p] = true
		}
	}
	var out []Item
next:
	for _, it := range items {
		d := it.Display()
		if it.Dir && parents[d] {
			continue
		}
		for p := d; p != ""; p = up(p) {
			if ex[p] {
				continue next
			}
		}
		out = append(out, it)
	}
	return out
}
