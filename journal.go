//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Nhật ký hoàn tác. Lưu trong registry thay vì file: thay đổi cấp hệ thống nằm
// ở HKLM nên chỉ admin sửa được nhật ký, phần mềm thường không thể cài cắm
// nội dung để ta "khôi phục" hộ bằng quyền admin.
const journalKey = `SOFTWARE\WinCare\Journal`

type change struct {
	ID     string     `json:"id"`
	Time   int64      `json:"time"`
	Title  string     `json:"title"`
	Kind   string     `json:"kind"` // value | key | path | service
	Hive   string     `json:"hive"`
	Key    string     `json:"key,omitempty"`
	Values []regValue `json:"values,omitempty"`
	Absent bool       `json:"absent,omitempty"` // trước đó giá trị chưa tồn tại
	Text   string     `json:"text,omitempty"`
	Start  uint32     `json:"start,omitempty"`
	Delay  bool       `json:"delay,omitempty"`
}

func record(c *change) error {
	c.Time = time.Now().UnixMilli()
	c.ID = fmt.Sprintf("%s-%d", c.Hive, time.Now().UnixNano())
	k, _, err := registry.CreateKey(hives[c.Hive], journalKey, registry.SET_VALUE)
	if err != nil {
		return accessErr(err)
	}
	defer k.Close()
	b, _ := json.Marshal(c)
	return k.SetStringValue(c.ID, string(b))
}

func forget(c change) {
	if k, err := registry.OpenKey(hives[c.Hive], journalKey, registry.SET_VALUE); err == nil {
		k.DeleteValue(c.ID)
		k.Close()
	}
}

func journal() []change {
	out := []change{}
	for hive, root := range hives {
		k, err := registry.OpenKey(root, journalKey, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadValueNames(-1)
		for _, n := range names {
			s, _, _ := k.GetStringValue(n)
			var c change
			// Mục trong HKCU chỉ được phép tác động HKCU.
			if json.Unmarshal([]byte(s), &c) == nil && c.Hive == hive && c.ID == n {
				out = append(out, c)
			}
		}
		k.Close()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out
}

// recorded ghi nhật ký TRƯỚC rồi mới thay đổi; nếu thay đổi thất bại thì gỡ
// mục nhật ký đi. Nhờ vậy không bao giờ có thay đổi mà thiếu đường lui.
func recorded(c change, do func() error) error {
	if err := record(&c); err != nil {
		return err
	}
	if err := do(); err != nil {
		forget(c)
		return accessErr(err)
	}
	return nil
}

func undoAllowed(key string) bool {
	k := strings.ToLower(key)
	for _, p := range []string{runKey, run32Key, approvedKey, uninstallKey, uninstall32Key} {
		p = strings.ToLower(p)
		if k == p || strings.HasPrefix(k, p+`\`) {
			return true
		}
	}
	return false
}

func planUndo(id string) ([]action, error) {
	for _, c := range journal() {
		if c.ID != id {
			continue
		}
		if c.Hive == "HKLM" && !isAdmin {
			return nil, errAdmin
		}
		where, before, after := c.describe()
		return []action{{Title: "Hoàn tác: " + c.Title, Where: where, Before: before, After: after, run: func() error {
			if err := c.revert(); err != nil {
				return accessErr(err)
			}
			forget(c)
			return nil
		}}}, nil
	}
	return nil, errors.New("Không tìm thấy thay đổi này")
}

// describe cho biết hoàn tác sẽ ghi gì, và hiện tại đang là gì.
func (c change) describe() (where, before, after string) {
	where = c.Hive + `\` + c.Key
	switch c.Kind {
	case "service":
		where = `HKLM\SYSTEM\CurrentControlSet\Services\` + c.Key
		before, after = "(không còn dịch vụ này)", viStart[fromU32(c.Start, c.Delay)]
		if h, done, err := openSvc(c.Key, windows.SERVICE_QUERY_CONFIG); err == nil {
			defer done()
			if _, start, delayed, _, err := svcConfig(h); err == nil {
				before = viStart[fromU32(start, delayed)]
			}
		}
	case "path":
		where = c.Hive + `\` + envKey(c.Hive) + ", giá trị Path"
		before, _, _ = readPath(c.Hive)
		after = c.pathBack(before)
	default:
		k, err := registry.OpenKey(hives[c.Hive], c.Key, registry.QUERY_VALUE)
		show := func(name string) string {
			if err != nil {
				return "(chưa có)"
			}
			v, e := readRaw(k, name)
			if e != nil {
				return "(chưa có)"
			}
			return rawText(v)
		}
		if err == nil {
			defer k.Close()
		}
		if c.Absent {
			return where, c.Text + " = " + show(c.Text), c.Text + ": (xóa)"
		}
		var b, a []string
		for _, v := range c.Values {
			b = append(b, v.Name+" = "+show(v.Name))
			a = append(a, v.Name+" = "+rawText(v))
		}
		before, after = strings.Join(b, "\n"), strings.Join(a, "\n")
	}
	return
}

func (c change) pathBack(p string) string {
	for _, e := range strings.Split(p, ";") {
		if e == c.Text {
			return p
		}
	}
	return strings.TrimRight(p, ";") + ";" + c.Text
}

func (c change) revert() error {
	switch c.Kind {
	case "service":
		return setStart(c.Key, c.Start, c.Delay)
	case "path":
		return editPath(c.Hive, func(p string) (string, bool) {
			np := c.pathBack(p)
			return np, np != p
		})
	case "value", "key":
		if !undoAllowed(c.Key) {
			return errors.New("Khóa registry ngoài phạm vi cho phép")
		}
		k, _, err := registry.CreateKey(hives[c.Hive], c.Key, registry.SET_VALUE)
		if err != nil {
			return err
		}
		defer k.Close()
		if c.Absent {
			if err := k.DeleteValue(c.Text); err != nil && !errors.Is(err, registry.ErrNotExist) {
				return err
			}
			return nil
		}
		for _, v := range c.Values {
			if err := writeRaw(k, v); err != nil {
				return err
			}
		}
		return nil
	}
	return errors.New("Loại thay đổi không hỗ trợ")
}
