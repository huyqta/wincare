package core

import (
	"cmp"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Artifact là thư mục do công cụ lập trình sinh ra và tạo lại được bằng một lệnh.
type Artifact struct {
	Path    string `json:"path"`
	Project string `json:"project"`
	Kind    string `json:"kind"`
	Restore string `json:"restore"` // lệnh để có lại thư mục này
	Bytes   int64  `json:"bytes"`
	Files   int64  `json:"files"`
	Used    int64  `json:"used"` // lần cuối dự án có thay đổi
}

type DevProgress struct{ Dirs, Found atomic.Int64 }

// Bằng chứng dự án tạo lại được: có file khóa phiên bản hoặc nằm trong kho git.
// Nhờ vậy node_modules bên trong một phần mềm đã cài không bị nhận nhầm.
var lockFiles = []string{".git", "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "cargo.lock", "pnpm-workspace.yaml"}

func artifactKind(name string, has func(...string) bool, ext func(string) bool, evidence bool) (kind, restore string) {
	switch strings.ToLower(name) {
	case "node_modules":
		if has("package.json") && evidence {
			return "Node.js", "npm install, pnpm install hoặc yarn"
		}
	case ".next", ".nuxt", ".turbo", ".parcel-cache", ".svelte-kit", ".angular":
		if has("package.json") {
			return "Bản dựng web", "chạy lại lệnh build hoặc dev"
		}
	case "target":
		if has("cargo.toml") && evidence {
			return "Rust", "cargo build"
		}
		if has("pom.xml") {
			return "Java", "mvn package"
		}
	case ".venv", "venv":
		if has("requirements.txt", "pyproject.toml", "pipfile", "setup.py", "uv.lock", "environment.yml") {
			return "Python", "tạo lại môi trường rồi cài gói từ requirements hoặc pyproject"
		}
	case "obj":
		if ext("proj") {
			return ".NET", "dotnet build"
		}
	case "build", ".gradle":
		if has("build.gradle", "build.gradle.kts") {
			return "Java, Android", "gradlew build"
		}
	}
	return "", ""
}

// FindArtifacts tìm trong các thư mục gốc. Không đi vào thư mục ẩn (.vscode,
// .cargo...) vì ở đó node_modules là của phần mềm chứ không phải dự án của bạn.
func FindArtifacts(ctx context.Context, roots []string, skip func(string) bool, pr *DevProgress) []Artifact {
	var out []Artifact
	var walk func(dir string, evidence bool, depth int)
	walk = func(dir string, evidence bool, depth int) {
		if ctx.Err() != nil || depth > 14 || skip != nil && skip(dir) {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		pr.Dirs.Add(1)
		names := map[string]bool{}
		for _, e := range ents {
			names[strings.ToLower(e.Name())] = true
		}
		has := func(ns ...string) bool { return slices.ContainsFunc(ns, func(n string) bool { return names[n] }) }
		ext := func(suffix string) bool {
			for n := range names {
				if strings.HasSuffix(n, suffix) && strings.Contains(n, ".") {
					return true
				}
			}
			return false
		}
		evidence = evidence || has(lockFiles...)
		add := func(p, kind, restore string) {
			a := Artifact{Path: p, Project: dir, Kind: kind, Restore: restore, Used: lastUsed(dir, p, ents)}
			w := newWalker(ctx, nil)
			var b, n atomic.Int64
			w.walk(p, visitor{file: func(_ string, i fs.FileInfo) { b.Add(i.Size()); n.Add(1) }})
			w.wg.Wait()
			a.Bytes, a.Files = b.Load(), n.Load()
			if a.Files > 0 {
				out = append(out, a)
				pr.Found.Add(1)
			}
		}
		for _, e := range ents {
			if e.Type() != fs.ModeDir {
				continue
			}
			p, low := filepath.Join(dir, e.Name()), strings.ToLower(e.Name())
			if k, r := artifactKind(e.Name(), has, ext, evidence); k != "" {
				add(p, k, r)
				continue
			}
			if low == "bin" && ext("proj") { // chỉ phần do trình biên dịch sinh ra
				for _, c := range []string{"Debug", "Release"} {
					if q := filepath.Join(p, c); isRealDir(q) {
						add(q, ".NET", "dotnet build")
					}
				}
				continue
			}
			if low == "node_modules" || strings.HasPrefix(low, ".") || strings.HasPrefix(low, "$") {
				continue
			}
			walk(p, evidence, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, false, 0)
	}
	slices.SortFunc(out, func(a, b Artifact) int { return cmp.Compare(b.Bytes, a.Bytes) })
	return out
}

func lastUsed(project, artifact string, ents []fs.DirEntry) int64 {
	var t time.Time
	see := func(i fs.FileInfo, err error) {
		if err == nil && i.ModTime().After(t) {
			t = i.ModTime()
		}
	}
	for _, e := range ents {
		if e.Type().IsRegular() {
			see(e.Info())
		}
	}
	for _, p := range []string{filepath.Join(project, ".git", "index"), filepath.Join(project, ".git", "HEAD"), artifact} {
		see(os.Stat(p))
	}
	if sub, err := os.ReadDir(artifact); err == nil && len(sub) < 200 {
		for _, e := range sub {
			see(e.Info())
		}
	}
	return t.UnixMilli()
}

// ---------- Mô hình Ollama ----------

type OllamaModel struct {
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"` // phần thực sự giải phóng được khi xóa
	Total int64  `json:"total"`
	MTime int64  `json:"mtime"`
	man   string
	blobs []string
}

var digest = regexp.MustCompile(`^sha256[:-]([0-9a-f]{64})$`)

// OllamaModels đọc các manifest. Nhiều mô hình có thể dùng chung một phần dữ
// liệu, nên chỉ tính phần không mô hình nào khác cần tới.
func OllamaModels(dir string) []OllamaModel {
	var out []OllamaModel
	users, size := map[string]int{}, map[string]int64{}
	base := filepath.Join(dir, "manifests")
	filepath.WalkDir(base, func(p string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return nil
		}
		type layer struct {
			Digest string
			Size   int64
		}
		var m struct {
			Config layer
			Layers []layer
		}
		b, err := os.ReadFile(p)
		if err != nil || len(b) > 1<<20 || json.Unmarshal(b, &m) != nil {
			return nil
		}
		rel, _ := filepath.Rel(base, p)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 3 {
			return nil
		}
		name := strings.TrimPrefix(strings.Join(parts[1:len(parts)-1], "/"), "library/") + ":" + parts[len(parts)-1]
		o := OllamaModel{Name: name, man: filepath.Join("manifests", rel)}
		if i, err := e.Info(); err == nil {
			o.MTime = i.ModTime().UnixMilli()
		}
		for _, l := range append(m.Layers, m.Config) {
			d := digest.FindStringSubmatch(l.Digest)
			if d == nil {
				continue
			}
			f := filepath.Join("blobs", "sha256-"+d[1])
			if slices.Contains(o.blobs, f) {
				continue
			}
			o.blobs = append(o.blobs, f)
			users[f]++
			if i, err := os.Lstat(filepath.Join(dir, f)); err == nil && i.Mode().IsRegular() {
				size[f] = i.Size()
			}
			o.Total += size[f]
		}
		out = append(out, o)
		return nil
	})
	for i := range out {
		own := out[i].blobs[:0:0]
		for _, f := range out[i].blobs {
			if users[f] == 1 {
				own = append(own, f)
				out[i].Bytes += size[f]
			}
		}
		out[i].blobs = own
	}
	slices.SortFunc(out, func(a, b OllamaModel) int { return cmp.Compare(b.Total, a.Total) })
	return out
}

// OllamaItems: manifest xóa trước, dữ liệu chỉ xóa sau khi manifest đã mất, để
// không bao giờ còn một mô hình có tên mà thiếu dữ liệu.
func OllamaItems(dir string, m OllamaModel) []Item {
	var out []Item
	add := func(rel, after string) {
		p := filepath.Join(dir, rel)
		if i, err := os.Lstat(p); err == nil && i.Mode().IsRegular() {
			out = append(out, Item{Rel: rel, Path: p, Size: i.Size(), MTime: i.ModTime(), After: after})
		}
	}
	add(m.man, "")
	for _, b := range m.blobs {
		add(b, m.man)
	}
	return out
}
