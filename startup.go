//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"wincare/core"
)

const (
	runKey         = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	run32Key       = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Run`
	approvedKey    = `SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved`
	uninstallKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`
	uninstall32Key = `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`
	sysEnvKey      = `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`
)

// ---------- Khởi động cùng Windows ----------

type startupItem struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	Exe     string `json:"exe"`
	Scope   string `json:"scope"`
	Enabled bool   `json:"enabled"`
	Missing bool   `json:"missing"`
	hive    string
	key     string // khóa Run, rỗng nếu là thư mục Startup
	appr    string // nhánh StartupApproved tương ứng
}

func startupItems() []startupItem {
	out := []startupItem{}
	add := func(it startupItem) {
		it.ID = it.hive + "|" + it.appr + "|" + it.Name
		it.Scope = map[string]string{"HKCU": "Tài khoản của bạn", "HKLM": "Mọi tài khoản"}[it.hive]
		it.Enabled = true
		if k, err := registry.OpenKey(hives[it.hive], approvedKey+`\`+it.appr, registry.QUERY_VALUE); err == nil {
			// Byte đầu lẻ = đã tắt. Đây chính là cơ chế của Task Manager.
			if v, err := readRaw(k, it.Name); err == nil && len(v.Data) > 0 {
				it.Enabled = v.Data[0]&1 == 0
			}
			k.Close()
		}
		out = append(out, it)
	}
	for _, src := range []struct{ hive, key, appr string }{
		{"HKCU", runKey, "Run"}, {"HKLM", runKey, "Run"}, {"HKLM", run32Key, "Run32"},
	} {
		k, err := registry.OpenKey(hives[src.hive], src.key, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadValueNames(-1)
		for _, n := range names {
			cmd, _, err := k.GetStringValue(n)
			if err != nil || n == "" || cmd == "" {
				continue
			}
			exe, st := findExe(cmd)
			add(startupItem{Name: n, Command: cmd, Exe: exe, Missing: st == core.ExeMissing, hive: src.hive, key: src.key, appr: src.appr})
		}
		k.Close()
	}
	for hive, id := range map[string]*windows.KNOWNFOLDERID{"HKCU": windows.FOLDERID_Startup, "HKLM": windows.FOLDERID_CommonStartup} {
		dir, err := windows.KnownFolderPath(id, 0)
		if err != nil {
			continue
		}
		ents, _ := os.ReadDir(dir)
		for _, e := range ents {
			if e.IsDir() || strings.EqualFold(e.Name(), "desktop.ini") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			add(startupItem{Name: e.Name(), Command: p, Exe: p, hive: hive, appr: "StartupFolder"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func planStartup(id string, on bool) ([]action, error) {
	for _, it := range startupItems() {
		if it.ID != id {
			continue
		}
		if it.Enabled == on {
			return nil, nil
		}
		if it.hive == "HKLM" && !isAdmin {
			return nil, errAdmin
		}
		word := map[bool]string{true: "Bật", false: "Tắt"}
		title := word[on] + " khởi động cùng Windows: " + it.Name
		return []action{{Title: title, Where: it.hive + `\` + approvedKey + `\` + it.appr + ", giá trị " + it.Name,
			Before: strings.ToLower(word[!on]), After: strings.ToLower(word[on]), Note: "Lệnh: " + it.Command,
			run: func() error { return writeStartup(it, on, title) }}}, nil
	}
	return nil, errors.New("Không tìm thấy mục khởi động")
}

func writeStartup(it startupItem, on bool, title string) error {
	key := approvedKey + `\` + it.appr
	k, _, err := registry.CreateKey(hives[it.hive], key, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return accessErr(err)
	}
	defer k.Close()
	c := change{Kind: "value", Hive: it.hive, Key: key, Text: it.Name, Title: title}
	if old, err := readRaw(k, it.Name); err == nil {
		c.Values = []regValue{old}
	} else {
		c.Absent = true
	}
	data := make([]byte, 12)
	data[0] = 2
	if !on {
		data[0] = 3
		ft := windows.NsecToFiletime(time.Now().UnixNano())
		binary.LittleEndian.PutUint32(data[4:], ft.LowDateTime)
		binary.LittleEndian.PutUint32(data[8:], ft.HighDateTime)
	}
	return recorded(c, func() error { return writeRaw(k, regValue{it.Name, registry.BINARY, data}) })
}

// ---------- Ứng dụng đã cài và thiết lập thừa ----------

type app struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Publisher string `json:"publisher"`
	Date      string `json:"date"`
	Bytes     uint64 `json:"bytes"`
	orphan    string // lý do được coi là thừa
	hive, key string
}

func apps() []app {
	out := []app{}
	for _, src := range []struct{ hive, key string }{{"HKCU", uninstallKey}, {"HKLM", uninstallKey}, {"HKLM", uninstall32Key}} {
		k, err := registry.OpenKey(hives[src.hive], src.key, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		subs, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, sub := range subs {
			key := src.key + `\` + sub
			k, err := registry.OpenKey(hives[src.hive], key, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			str := func(n string) string { s, _, _ := k.GetStringValue(n); return s }
			num := func(n string) uint64 { v, _, _ := k.GetIntegerValue(n); return v }
			a := app{Name: str("DisplayName"), Version: str("DisplayVersion"), Publisher: str("Publisher"),
				Date: str("InstallDate"), Bytes: num("EstimatedSize") << 10, hive: src.hive, key: key}
			if a.Name != "" && num("SystemComponent") != 1 && str("ParentKeyName") == "" {
				// Chỉ coi là thừa khi mọi dấu vết đều mất: trình gỡ, thư mục cài, biểu tượng.
				// Gói MSI bỏ qua vì trình gỡ do Windows Installer quản lý.
				exe, st := findExe(str("UninstallString"))
				loc := strings.Trim(expand(str("InstallLocation")), `" `)
				_, icon := findExe(str("DisplayIcon"))
				if num("WindowsInstaller") != 1 && st == core.ExeMissing && icon != core.ExeFound && (loc == "" || gone(loc)) {
					a.orphan = exe
				}
				out = append(out, a)
			}
			k.Close()
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out
}

// gone: đường dẫn cục bộ chắc chắn không còn.
func gone(p string) bool {
	return len(p) > 3 && p[1] == ':' && statExe(p) == core.ExeMissing
}

type leftover struct {
	ID     string `json:"id"`
	Group  string `json:"group"`
	Name   string `json:"name"`
	Detail string `json:"detail"`
	Admin  bool   `json:"admin"`
	plan   action
}

func leftovers() []leftover {
	out := []leftover{}
	for _, it := range startupItems() {
		if !it.Missing {
			continue
		}
		out = append(out, leftover{ID: "run|" + it.ID, Group: "Mục khởi động trỏ tới file đã mất", Name: it.Name, Detail: it.Exe,
			Admin: it.hive == "HKLM", plan: action{Title: "Xóa mục khởi động hỏng: " + it.Name,
				Where: it.hive + `\` + it.key + ", giá trị " + it.Name, Before: it.Command, After: "(xóa)", run: func() error {
					k, err := registry.OpenKey(hives[it.hive], it.key, registry.SET_VALUE|registry.QUERY_VALUE)
					if err != nil {
						return accessErr(err)
					}
					defer k.Close()
					old, err := readRaw(k, it.Name)
					if err != nil {
						return err
					}
					return recorded(change{Kind: "value", Hive: it.hive, Key: it.key, Text: it.Name, Values: []regValue{old},
						Title: "Xóa mục khởi động hỏng: " + it.Name}, func() error { return k.DeleteValue(it.Name) })
				}}})
	}
	for _, a := range apps() {
		if a.orphan == "" {
			continue
		}
		out = append(out, leftover{ID: "app|" + a.hive + `\` + a.key, Group: "Ứng dụng đã gỡ nhưng còn trong danh sách cài đặt", Name: a.Name,
			Detail: "Không còn trình gỡ: " + a.orphan, Admin: a.hive == "HKLM", plan: action{Title: "Xóa khỏi danh sách cài đặt: " + a.Name, Where: a.hive + `\` + a.key,
				Before: dumpKey(a), After: "(xóa cả khóa này)", run: func() error { return removeUninstall(a) }}})
	}
	for _, hive := range []string{"HKCU", "HKLM"} {
		p, _, err := readPath(hive)
		if err != nil {
			continue
		}
		for _, e := range strings.Split(p, ";") {
			if e == "" || !gone(strings.Trim(expand(e), `" `)) {
				continue
			}
			after, _ := core.RemovePathEntry(p, e)
			out = append(out, leftover{ID: "path|" + hive + "|" + e, Group: "Thư mục không còn tồn tại trong biến PATH", Name: e,
				Detail: map[string]string{"HKCU": "PATH của tài khoản", "HKLM": "PATH hệ thống"}[hive], Admin: hive == "HKLM",
				plan: action{Title: "Bỏ khỏi PATH: " + e, Where: hive + `\` + envKey(hive) + ", giá trị Path", Before: p, After: after, run: func() error {
					return recorded(change{Kind: "path", Hive: hive, Text: e, Title: "Bỏ khỏi PATH: " + e}, func() error {
						return editPath(hive, func(p string) (string, bool) { return core.RemovePathEntry(p, e) })
					})
				}}})
		}
	}
	return out
}

func planLeftover(id string) ([]action, error) {
	for _, l := range leftovers() {
		if l.ID == id {
			if l.Admin && !isAdmin {
				return nil, errAdmin
			}
			return []action{l.plan}, nil
		}
	}
	return nil, errors.New("Mục này không còn hoặc đã hợp lệ trở lại")
}

// dumpKey liệt kê mọi giá trị trong khóa sắp bị xóa.
func dumpKey(a app) string {
	k, err := registry.OpenKey(hives[a.hive], a.key, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	names, _ := k.ReadValueNames(-1)
	sort.Strings(names)
	var lines []string
	for _, n := range names {
		if v, err := readRaw(k, n); err == nil {
			lines = append(lines, n+" = "+rawText(v))
		}
	}
	return strings.Join(lines, "\n")
}

func removeUninstall(a app) error {
	k, err := registry.OpenKey(hives[a.hive], a.key, registry.QUERY_VALUE|registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return accessErr(err)
	}
	subs, _ := k.ReadSubKeyNames(-1)
	names, _ := k.ReadValueNames(-1)
	c := change{Kind: "key", Hive: a.hive, Key: a.key, Title: "Xóa khỏi danh sách cài đặt: " + a.Name}
	for _, n := range names {
		v, err := readRaw(k, n)
		if err != nil {
			k.Close()
			return err
		}
		c.Values = append(c.Values, v)
	}
	k.Close()
	if len(subs) > 0 {
		return errors.New("Mục này có khóa con nên không tự xóa được")
	}
	return recorded(c, func() error { return registry.DeleteKey(hives[a.hive], a.key) })
}

// ---------- Biến PATH ----------

func envKey(hive string) string {
	if hive == "HKLM" {
		return sysEnvKey
	}
	return "Environment"
}

func readPath(hive string) (string, uint32, error) {
	k, err := registry.OpenKey(hives[hive], envKey(hive), registry.QUERY_VALUE)
	if err != nil {
		return "", 0, err
	}
	defer k.Close()
	return k.GetStringValue("Path")
}

func editPath(hive string, f func(string) (string, bool)) error {
	p, typ, err := readPath(hive)
	if err != nil {
		return err
	}
	np, changed := f(p)
	if !changed {
		return nil
	}
	k, err := registry.OpenKey(hives[hive], envKey(hive), registry.SET_VALUE)
	if err != nil {
		return accessErr(err)
	}
	defer k.Close()
	// Giữ nguyên kiểu EXPAND_SZ, nếu không %SystemRoot% trong PATH sẽ hỏng.
	if typ == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", np)
	} else {
		err = k.SetStringValue("Path", np)
	}
	if err == nil {
		go broadcastEnv()
	}
	return err
}
