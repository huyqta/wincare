package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DupFile struct {
	Path  string    `json:"path"`
	MTime int64     `json:"mtime"`
	mod   time.Time // để biết file có bị đổi sau khi so sánh hay không
}

// DupGroup là các file có nội dung giống hệt nhau từng byte (SHA-256).
type DupGroup struct {
	Size  int64     `json:"size"`
	Files []DupFile `json:"files"`
}

func (g DupGroup) Waste() int64 { return g.Size * int64(len(g.Files)-1) }

type DupProgress struct {
	Found atomic.Int64 // file đã liệt kê
	Todo  atomic.Int64 // byte cần đọc
	Done  atomic.Int64 // byte đã đọc
}

const edge = 64 << 10

// FindDupes lọc ba bước để đọc ít nhất có thể: cùng dung lượng, rồi cùng phần
// đầu và cuối, cuối cùng mới băm toàn bộ nội dung.
func FindDupes(ctx context.Context, root string, least int64, skip func(string) bool, pr *DupProgress) ([]DupGroup, error) {
	if _, err := os.ReadDir(root); err != nil {
		return nil, err
	}
	type file struct {
		path string
		info fs.FileInfo
	}
	var mu sync.Mutex
	bySize := map[int64][]file{}
	w := newWalker(ctx, nil)
	w.skip = skip
	w.walk(root, visitor{file: func(p string, i fs.FileInfo) {
		pr.Found.Add(1)
		if i.Size() < max(least, 1) || !onDisk(i) {
			return
		}
		mu.Lock()
		bySize[i.Size()] = append(bySize[i.Size()], file{p, i})
		mu.Unlock()
	}})
	w.wg.Wait()

	// each chạy việc trên 4 luồng: đủ nhanh cho SSD mà không làm HDD loạn đầu đọc.
	each := func(gs [][]file, do func([]file)) {
		ch, wg := make(chan []file), sync.WaitGroup{}
		for range 4 {
			wg.Go(func() {
				for g := range ch {
					if ctx.Err() == nil {
						do(g)
					}
				}
			})
		}
		for _, g := range gs {
			ch <- g
		}
		close(ch)
		wg.Wait()
	}
	split := func(g []file, full bool) [][]file {
		m := map[[32]byte][]file{}
		for _, f := range g {
			if h, ok := hashFile(ctx, f.path, f.info.Size(), full, &pr.Done); ok {
				m[h] = append(m[h], f)
			}
		}
		var out [][]file
		for _, x := range m {
			if len(x) > 1 {
				out = append(out, x)
			}
		}
		return out
	}
	var first, second [][]file
	for _, g := range bySize {
		if g = dropHardLinks(g, func(f file) string { return f.path }); len(g) > 1 {
			first = append(first, g)
			pr.Todo.Add(int64(len(g)) * min(g[0].info.Size(), 2*edge))
		}
	}
	out := []DupGroup{}
	each(first, func(g []file) {
		r := split(g, false)
		mu.Lock()
		defer mu.Unlock()
		for _, x := range r {
			if x[0].info.Size() > 2*edge {
				pr.Todo.Add(int64(len(x)) * x[0].info.Size())
			}
			second = append(second, x)
		}
	})
	each(second, func(g []file) {
		r := [][]file{g}
		if g[0].info.Size() > 2*edge {
			r = split(g, true)
		}
		for _, x := range r {
			d := DupGroup{Size: x[0].info.Size()}
			for _, f := range x {
				d.Files = append(d.Files, DupFile{f.path, f.info.ModTime().UnixMilli(), f.info.ModTime()})
			}
			slices.SortFunc(d.Files, func(a, b DupFile) int { return strings.Compare(a.Path, b.Path) })
			mu.Lock()
			out = append(out, d)
			mu.Unlock()
		}
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b DupGroup) int {
		return cmp.Or(cmp.Compare(b.Waste(), a.Waste()), strings.Compare(a.Files[0].Path, b.Files[0].Path))
	})
	return out, nil
}

func hashFile(ctx context.Context, path string, size int64, full bool, done *atomic.Int64) (sum [32]byte, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return sum, false
	}
	defer f.Close()
	h := sha256.New()
	copyN := func(n int64) bool {
		for n > 0 {
			if ctx.Err() != nil {
				return false
			}
			c, err := io.CopyN(h, f, min(n, 4<<20))
			done.Add(c)
			if n -= c; err != nil {
				return false // file ngắn đi giữa chừng: coi như không so được
			}
		}
		return true
	}
	if full || size <= 2*edge {
		ok = copyN(size)
	} else if ok = copyN(edge); ok {
		_, err = f.Seek(-edge, io.SeekEnd)
		ok = err == nil && copyN(edge)
	}
	h.Sum(sum[:0])
	return sum, ok
}

// dropHardLinks: nhiều tên cùng trỏ tới một file thì xóa bớt không giải phóng gì.
func dropHardLinks[T any](g []T, path func(T) string) []T {
	if len(g) < 2 {
		return g
	}
	var infos []fs.FileInfo
	var out []T
next:
	for _, f := range g {
		i, err := os.Stat(path(f))
		if err != nil {
			continue
		}
		for _, o := range infos {
			if os.SameFile(i, o) {
				continue next
			}
		}
		infos = append(infos, i)
		out = append(out, f)
	}
	return out
}

// CheckDupes đảm bảo mỗi nhóm luôn còn ít nhất một bản nguyên vẹn. Trả về hàm
// kiểm tra lại ngay trước khi xóa, và lỗi nếu lựa chọn không an toàn.
func CheckDupes(groups []DupGroup, chosen []string) (func() string, string) {
	pick := map[string]bool{}
	for _, c := range chosen {
		pick[c] = true
	}
	type need struct {
		keep []DupFile
		size int64
	}
	var needs []need
	seen := 0
	for _, g := range groups {
		var keep []DupFile
		n := 0
		for _, f := range g.Files {
			if pick[f.Path] {
				n++
			} else {
				keep = append(keep, f)
			}
		}
		if n > 0 && len(keep) == 0 {
			return nil, "Phải giữ lại ít nhất một bản của " + filepath.Base(g.Files[0].Path)
		}
		if n > 0 {
			needs = append(needs, need{keep, g.Size})
		}
		seen += n
	}
	if seen != len(pick) {
		return nil, "Có file không nằm trong kết quả so sánh. Hãy quét lại"
	}
	return func() string {
		for _, n := range needs {
			if !slices.ContainsFunc(n.keep, func(f DupFile) bool {
				i, err := os.Stat(f.Path)
				return err == nil && i.Size() == n.size && i.ModTime().Equal(f.mod)
			}) {
				return "Bản cần giữ " + n.keep[0].Path + " đã bị đổi hoặc không còn. Chưa xóa gì, hãy quét lại"
			}
		}
		return ""
	}, ""
}
