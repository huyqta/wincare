package core

import (
	"cmp"
	"container/heap"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Cây dung lượng giữ trong RAM sau một lần quét, nên đi sâu vào từng thư mục
// là tức thì. File dưới 1 MB được gộp lại để cây của cả ổ đĩa không quá lớn.
const smallFile = 1 << 20

type Node struct {
	Name   string
	Bytes  int64
	Files  int64
	Dir    bool
	Kids   []*Node
	smallB int64 // tổng các file nhỏ nằm ngay trong thư mục
	smallN int64
}

type SizeItem struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	MTime int64  `json:"mtime"`
}

type Progress struct{ Files, Bytes, Errors atomic.Int64 }

type Analysis struct {
	Path    string
	Root    *Node
	Errors  int64
	Largest []SizeItem
	Millis  int64
}

type minHeap []SizeItem

func (h minHeap) Len() int           { return len(h) }
func (h minHeap) Less(i, j int) bool { return h[i].Bytes < h[j].Bytes }
func (h minHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *minHeap) Push(x any)        { *h = append(*h, x.(SizeItem)) }
func (h *minHeap) Pop() any {
	o := *h
	x := o[len(o)-1]
	*h = o[:len(o)-1]
	return x
}

// Analyze quét song song. Mỗi goroutine chỉ ghi vào nút của riêng nó nên không
// cần khóa; tổng được cộng dồn một lần ở cuối.
func Analyze(ctx context.Context, root string, top int, pr *Progress) (*Analysis, error) {
	start := time.Now()
	if _, err := os.ReadDir(root); err != nil {
		return nil, err
	}
	var mu sync.Mutex
	h := &minHeap{}
	var floor atomic.Int64
	sem, wg := make(chan struct{}, 48), sync.WaitGroup{}
	var walk func(string, *Node)
	walk = func(path string, n *Node) {
		if ctx.Err() != nil {
			return
		}
		ents, err := os.ReadDir(path)
		if err != nil {
			pr.Errors.Add(1)
		}
		for _, e := range ents {
			switch t := e.Type(); {
			case t == fs.ModeDir: // junction/symlink không khớp nên không bị đếm hai lần
				k := &Node{Name: e.Name(), Dir: true}
				n.Kids = append(n.Kids, k)
				p := filepath.Join(path, k.Name)
				select {
				case sem <- struct{}{}:
					wg.Go(func() { defer func() { <-sem }(); walk(p, k) })
				default:
					walk(p, k)
				}
			case t.IsRegular():
				i, err := e.Info()
				if err != nil || !onDisk(i) { // bỏ qua file OneDrive chỉ nằm trên mây
					continue
				}
				b := i.Size()
				pr.Files.Add(1)
				pr.Bytes.Add(b)
				if b < smallFile {
					n.smallB += b
					n.smallN++
					continue
				}
				n.Kids = append(n.Kids, &Node{Name: e.Name(), Bytes: b, Files: 1})
				if b > floor.Load() {
					mu.Lock()
					heap.Push(h, SizeItem{e.Name(), filepath.Join(path, e.Name()), b, i.ModTime().UnixMilli()})
					if h.Len() > top {
						heap.Pop(h)
						floor.Store((*h)[0].Bytes)
					}
					mu.Unlock()
				}
			}
		}
	}
	rn := &Node{Name: root, Dir: true}
	walk(root, rn)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rn.sum()
	a := &Analysis{Path: root, Root: rn, Errors: pr.Errors.Load(), Largest: []SizeItem(*h), Millis: time.Since(start).Milliseconds()}
	slices.SortFunc(a.Largest, func(x, y SizeItem) int { return cmp.Compare(y.Bytes, x.Bytes) })
	return a, nil
}

func (n *Node) sum() {
	if !n.Dir {
		return
	}
	n.Bytes, n.Files = n.smallB, n.smallN
	for _, k := range n.Kids {
		k.sum()
		n.Bytes += k.Bytes
		n.Files += k.Files
	}
	slices.SortFunc(n.Kids, func(a, b *Node) int { return cmp.Compare(b.Bytes, a.Bytes) })
	n.Kids = slices.Clip(n.Kids)
}

// ViewNode là phần cây gửi cho giao diện.
type ViewNode struct {
	Name  string      `json:"name"`
	Path  string      `json:"path,omitempty"` // rỗng = phần gộp, không mở hay chọn được
	Bytes int64       `json:"bytes"`
	Files int64       `json:"files"`
	Dir   bool        `json:"dir"`
	Kids  []*ViewNode `json:"kids,omitempty"`
}

func (a *Analysis) find(path string) *Node {
	rel, err := filepath.Rel(a.Path, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil
	}
	n := a.Root
	if rel == "." {
		return n
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		i := slices.IndexFunc(n.Kids, func(k *Node) bool { return k.Dir && strings.EqualFold(k.Name, part) })
		if i < 0 {
			return nil
		}
		n = n.Kids[i]
	}
	return n
}

// View cắt cây quanh một thư mục: tầng đầu tối đa 200 mục, các tầng sâu hơn chỉ
// giữ lát đủ lớn để nhìn thấy. Phần bị cắt được gộp lại nên tổng luôn khớp.
func (a *Analysis) View(path string, depth int) *ViewNode {
	n := a.find(path)
	if n == nil {
		return nil
	}
	return n.view(filepath.Clean(path), depth, n.Bytes/250, true)
}

func (n *Node) view(path string, depth int, least int64, first bool) *ViewNode {
	v := &ViewNode{Name: n.Name, Path: path, Bytes: n.Bytes, Files: n.Files, Dir: n.Dir}
	if !n.Dir || depth == 0 {
		return v
	}
	restB, restN := n.smallB, n.smallN
	for i, k := range n.Kids {
		if (first && i < 200) || (!first && k.Bytes >= least && k.Bytes > 0) {
			v.Kids = append(v.Kids, k.view(filepath.Join(path, k.Name), depth-1, least, false))
		} else {
			restB += k.Bytes
			restN += k.Files
		}
	}
	if restN > 0 {
		v.Kids = append(v.Kids, &ViewNode{Name: "Các file nhỏ", Bytes: restB, Files: restN})
	}
	return v
}
