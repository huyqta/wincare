//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"wincare/core"
)

// Quy trình bắt buộc cho mọi thay đổi trên máy:
//
//	makePlan  lập danh sách chính xác, chỉ đọc
//	(giao diện hiện danh sách, người dùng bỏ bớt mục và duyệt)
//	approve   thực thi đúng danh sách đó, mỗi danh sách dùng một lần
//
// Máy chủ giữ danh sách; giao diện chỉ gửi lại mã và các mục bị bỏ chọn, nên
// không có cách nào thêm được một đường dẫn chưa hiện ra để duyệt.

// action là một thay đổi không phải xóa file: registry, dịch vụ, lệnh.
type action struct {
	Title  string `json:"title"`
	Where  string `json:"where"`
	Before string `json:"before"`
	After  string `json:"after"`
	Note   string `json:"note,omitempty"`
	run    func() error
}

type fileGroup struct {
	Name  string `json:"name"`
	Root  string `json:"root"`
	Files int    `json:"files"`
	Dirs  int    `json:"dirs"`
	Bytes int64  `json:"bytes"`
	items []core.Item
	base  string // gốc của Rel nếu khác Root (mục người dùng tự chọn)
}

func (g *fileGroup) count(items []core.Item) {
	g.Files, g.Dirs, g.Bytes = 0, 0, 0
	for _, i := range items {
		if i.Dir {
			g.Dirs++
		} else {
			g.Files++
			g.Bytes += i.Size
		}
	}
}

// approved: các mục còn lại sau khi bỏ chọn. Bỏ chọn thư mục gốc là bỏ cả nhóm.
func (g *fileGroup) approved(exclude []string) []core.Item {
	if slices.Contains(exclude, g.Root) {
		return nil
	}
	return core.Approved(g.items, exclude)
}

type plan struct {
	ID      string      `json:"plan"`
	Groups  []fileGroup `json:"groups"`
	Actions []action    `json:"actions"`
	Warn    []string    `json:"warn"`
	Recycle bool        `json:"recycle"` // chuyển vào thùng rác thay vì xóa hẳn
	req     req
	check   func() string // kiểm tra lần cuối trước khi xóa, trả lý do nếu phải dừng
	at      time.Time
}

const planTTL = 30 * time.Minute

var current struct {
	sync.Mutex
	p *plan // chỉ giữ một danh sách: lập cái mới thì cái cũ hết hiệu lực
}

var errStale = errors.New("Danh sách này đã hết hiệu lực. Hãy lập lại danh sách để duyệt")

func planActions(q req) ([]action, error) {
	switch q.Kind {
	case "service":
		return planService(q.ID, q.Start, q.Stop)
	case "startup":
		return planStartup(q.ID, q.On)
	case "leftover":
		return planLeftover(q.ID)
	case "undo":
		return planUndo(q.ID)
	case "monitor":
		return planMonitor(q.On)
	case "wifi":
		return planForgetWifi(q.ID)
	case "tool":
		return planTool(q.ID, q.Drive)
	}
	return nil, errors.New("Loại thao tác không hỗ trợ")
}

func makePlan(q req) (*plan, error) {
	p := &plan{ID: rand.Text(), Groups: []fileGroup{}, Actions: []action{}, Warn: []string{}, req: q}
	if q.Kind == "clean" {
		for _, id := range q.IDs {
			c, err := findCategory(id)
			if err != nil {
				return nil, err
			}
			if c.Admin && !isAdmin {
				return nil, errAdmin
			}
			gs := listCategory(context.Background(), c)
			for i := range gs {
				gs[i].count(gs[i].items)
			}
			p.Groups = append(p.Groups, gs...)
			if c.Warn != "" && len(gs) > 0 {
				p.Warn = append(p.Warn, c.Name+": "+c.Warn)
			}
		}
	} else if q.Kind == "delete" || q.Kind == "dupes" {
		if q.Kind == "dupes" {
			var why string
			if p.check, why = core.CheckDupes(dupGroups(), q.IDs); why != "" {
				return nil, errors.New(why)
			}
		}
		gs, warn, err := planDelete(q.IDs, q.Recycle)
		if err != nil {
			return nil, err
		}
		for i := range gs {
			gs[i].count(gs[i].items)
		}
		p.Groups, p.Warn, p.Recycle = append(p.Groups, gs...), append(p.Warn, warn...), q.Recycle
	} else if q.Kind == "dev" || q.Kind == "ollama" {
		var gs []fileGroup
		var warn []string
		var err error
		if q.Kind == "dev" {
			gs, warn, err = planDev(q.IDs)
		} else {
			gs, err = planOllama(q.IDs)
		}
		if err != nil {
			return nil, err
		}
		for i := range gs {
			gs[i].count(gs[i].items)
		}
		p.Groups, p.Warn = append(p.Groups, gs...), append(p.Warn, warn...)
	} else {
		a, err := planActions(q)
		if err != nil {
			return nil, err
		}
		p.Actions = append(p.Actions, a...)
	}
	p.at = time.Now()
	current.Lock()
	current.p = p
	current.Unlock()
	return p, nil
}

func getPlan(id string, take bool) (*plan, error) {
	current.Lock()
	defer current.Unlock()
	p := current.p
	if p == nil || id == "" || p.ID != id || time.Since(p.at) > planTTL {
		return nil, errStale
	}
	if take {
		current.p = nil
	}
	return p, nil
}

func cancelPlan(id string) { getPlan(id, true) }

type row struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Dir  bool   `json:"dir"`
}

// planItems trả từng trang của danh sách, kèm tổng số còn lại sau khi bỏ chọn.
func planItems(q req) (any, error) {
	p, err := getPlan(q.Plan, false)
	if err != nil {
		return nil, err
	}
	totals := append([]fileGroup{}, p.Groups...)
	for i := range totals {
		totals[i].count(totals[i].approved(q.Exclude))
	}
	rows, matched := []row{}, 0
	if q.Group >= 0 && q.Group < len(p.Groups) {
		find := strings.ToLower(q.Query)
		for _, it := range p.Groups[q.Group].items {
			d := it.Display()
			if find != "" && !strings.Contains(strings.ToLower(d), find) {
				continue
			}
			if matched++; matched > q.Offset && len(rows) < q.Limit {
				rows = append(rows, row{d, it.Size, it.Dir})
			}
		}
	}
	return map[string]any{"rows": rows, "matched": matched, "totals": totals}, nil
}

func approve(q req) (any, error) {
	p, err := getPlan(q.Plan, true)
	if err != nil {
		return nil, err
	}
	if len(p.Actions) > 0 {
		// Đọc lại trạng thái máy: nếu khác lúc duyệt thì không làm gì cả.
		now, err := planActions(p.req)
		if err != nil {
			return nil, err
		}
		same := len(now) == len(p.Actions)
		for i := 0; same && i < len(now); i++ {
			a, b := now[i], p.Actions[i]
			same = a.Title == b.Title && a.Where == b.Where && a.Before == b.Before && a.After == b.After
		}
		if !same {
			return nil, errors.New("Thiết lập đã thay đổi sau khi bạn xem. Chưa sửa gì cả, hãy xem lại và duyệt lần nữa")
		}
		for _, a := range p.Actions {
			if err := a.run(); err != nil {
				return nil, err
			}
		}
	}
	if p.check != nil {
		if why := p.check(); why != "" {
			return nil, errors.New(why)
		}
	}
	sum := core.Result{Skips: []core.Skip{}}
	for _, g := range p.Groups {
		var r core.Result
		if items := g.approved(q.Exclude); p.Recycle {
			r = recycleItems(items)
		} else if g.base != "" {
			r = core.DeleteItems(context.Background(), g.base, items)
		} else {
			r = core.DeleteItems(context.Background(), g.Root, items)
		}
		sum.Files, sum.Dirs, sum.Bytes = sum.Files+r.Files, sum.Dirs+r.Dirs, sum.Bytes+r.Bytes
		sum.Skips = append(sum.Skips, r.Skips...)
	}
	n := len(sum.Skips)
	if n > 1000 {
		sum.Skips = sum.Skips[:1000]
	}
	return map[string]any{"files": sum.Files, "dirs": sum.Dirs, "bytes": sum.Bytes, "skips": sum.Skips, "skipped": n}, nil
}
