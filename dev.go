//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/sys/windows/registry"

	"wincare/core"
)

// ---------- Tìm dự án lập trình ----------

var devJob struct {
	sync.Mutex
	cancel  context.CancelFunc
	prog    *core.DevProgress
	items   []core.Artifact
	roots   []string
	running bool
	done    bool
}

func env(name, fallback string) string {
	if v := os.Getenv(name); filepath.IsAbs(v) {
		return v
	}
	return fallback
}

// devRoots: thư mục cá nhân, cộng các ổ khác (dự án hay để ở D:, E:).
func devRoots() []string {
	out := []string{home}
	for _, d := range drives() {
		if d.Fixed && !d.Cloud && !d.Sys {
			out = append(out, d.Path)
		}
	}
	return out
}

func startDev(path string) error {
	roots := devRoots()
	if path = strings.TrimSpace(path); path != "" {
		path = filepath.Clean(path)
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() || !filepath.IsAbs(path) {
			return errors.New(`Nhập đường dẫn đầy đủ, ví dụ D:\Projects`)
		}
		roots = []string{path}
	}
	devJob.Lock()
	defer devJob.Unlock()
	if devJob.cancel != nil {
		devJob.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &core.DevProgress{}
	devJob.cancel, devJob.prog, devJob.items, devJob.roots, devJob.running, devJob.done = cancel, p, nil, roots, true, false
	prot, deny := protectedDirs(), forbiddenDirs()
	appData := filepath.Dir(local)
	skip := func(d string) bool {
		return strings.EqualFold(d, appData) || len(d) > 3 && core.Deletable(d+`\x`, prot, deny) != nil
	}
	go func() {
		defer guard("tìm dự án")
		defer cancel()
		items := core.FindArtifacts(ctx, roots, skip, p)
		devJob.Lock()
		defer devJob.Unlock()
		if devJob.prog == p {
			devJob.items, devJob.running, devJob.done = items, false, true
			logOnce("tìm dự án: xem %d thư mục, thấy %d mục", p.Dirs.Load(), len(items))
		}
	}()
	return nil
}

func devState() any {
	devJob.Lock()
	defer devJob.Unlock()
	m := map[string]any{"running": devJob.running, "done": devJob.done, "roots": devJob.roots, "items": append([]core.Artifact{}, devJob.items...)}
	if devJob.prog != nil {
		m["dirs"], m["found"] = devJob.prog.Dirs.Load(), devJob.prog.Found.Load()
	}
	return m
}

func planDev(ids []string) ([]fileGroup, []string, error) {
	devJob.Lock()
	known := map[string]core.Artifact{}
	for _, a := range devJob.items {
		known[a.Path] = a
	}
	devJob.Unlock()
	var out []fileGroup
	var clean []string
	warn := []string{"Trước khi duyệt, hãy đóng trình soạn thảo và máy chủ phát triển của các dự án này."}
	for _, id := range ids {
		a, ok := known[id]
		if !ok {
			return nil, nil, errors.New("Có thư mục không nằm trong kết quả tìm. Hãy tìm lại")
		}
		p, err := checkDeletable(a.Path)
		if err != nil {
			return nil, nil, err
		}
		clean = append(clean, p)
		items, _ := core.ListTree(context.Background(), p, true)
		if len(items) > 0 {
			out = append(out, fileGroup{Name: filepath.Base(a.Project) + ": " + filepath.Base(p), Root: p, base: filepath.Dir(p), items: items})
		}
	}
	return out, append(warn, cloudWarn(clean)...), nil
}

// ---------- Mô hình AI và máy ảo ----------

func ollamaDir() string { return env("OLLAMA_MODELS", filepath.Join(home, `.ollama\models`)) }

func planOllama(ids []string) ([]fileGroup, error) {
	dir := ollamaDir()
	var out []fileGroup
	for _, id := range ids {
		found := false
		for _, m := range core.OllamaModels(dir) {
			if m.Name == id {
				found = true
				out = append(out, fileGroup{Name: "Mô hình " + m.Name, Root: dir, base: dir, items: core.OllamaItems(dir, m)})
			}
		}
		if !found {
			return nil, errors.New("Không tìm thấy mô hình " + id)
		}
	}
	return out, nil
}

type vdisk struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
	Tip   string `json:"tip"`
}

// virtualDisks chỉ để xem: bên trong là cả một hệ điều hành và dữ liệu của bạn.
func virtualDisks() []vdisk {
	out, seen := []vdisk{}, map[string]bool{}
	add := func(name, p, tip string) {
		k := strings.ToLower(p)
		if i, err := os.Stat(p); err == nil && !i.IsDir() && !seen[k] {
			seen[k] = true
			out = append(out, vdisk{name, p, i.Size(), tip})
		}
	}
	const dockerTip = "Chạy docker system prune để xóa image, container không dùng, rồi Docker Desktop mới thu nhỏ được file này"
	for _, g := range []string{filepath.Join(local, `Docker\wsl\*\*.vhdx`), filepath.Join(local, `Docker\wsl\*.vhdx`)} {
		ms, _ := filepath.Glob(g)
		for _, m := range ms {
			add("Docker", m, dockerTip)
		}
	}
	const lxss = `SOFTWARE\Microsoft\Windows\CurrentVersion\Lxss`
	if k, err := registry.OpenKey(registry.CURRENT_USER, lxss, registry.ENUMERATE_SUB_KEYS); err == nil {
		subs, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, s := range subs {
			d, err := registry.OpenKey(registry.CURRENT_USER, lxss+`\`+s, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			name, _, _ := d.GetStringValue("DistributionName")
			base, _, _ := d.GetStringValue("BasePath")
			d.Close()
			add("WSL "+name, filepath.Join(strings.TrimPrefix(base, `\\?\`), "ext4.vhdx"), "Dọn bên trong bản Linux này. File không tự nhỏ lại, cần chạy wsl --shutdown rồi thu gọn")
		}
	}
	return out
}

func devExtras() any {
	m := core.OllamaModels(ollamaDir())
	if m == nil {
		m = []core.OllamaModel{}
	}
	return map[string]any{"models": m, "modelDir": ollamaDir(), "disks": virtualDisks()}
}
