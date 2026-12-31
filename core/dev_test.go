package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArtifacts(t *testing.T) {
	r := t.TempDir()
	for _, f := range []string{
		"web/package.json", "web/pnpm-lock.yaml", "web/node_modules/a/i.js", "web/.next/x", "web/src/a.ts",
		"mono/.git/HEAD", "mono/pkgs/ui/package.json", "mono/pkgs/ui/node_modules/b/i.js",
		"rs/Cargo.toml", "rs/Cargo.lock", "rs/target/debug/x.exe",
		"py/requirements.txt", "py/.venv/lib/x.py", "la/venv/x.py",
		"cs/App.csproj", "cs/obj/x", "cs/bin/Debug/x.dll", "cs/bin/data.db",
		"PhanMem/resources/app/package.json", "PhanMem/resources/app/node_modules/c/i.js", // phần mềm đã cài
		".vscode/extensions/e/package.json", ".vscode/extensions/e/package-lock.json", ".vscode/extensions/e/node_modules/d/i.js",
		"docs/target/bao-cao.docx", "docs/build/a.txt",
	} {
		write(t, filepath.Join(r, f), 10, 0)
	}
	var got []string
	for _, a := range FindArtifacts(context.Background(), []string{r}, nil, &DevProgress{}) {
		rel, _ := filepath.Rel(r, a.Path)
		got = append(got, filepath.ToSlash(rel))
		if a.Used == 0 || a.Bytes == 0 {
			t.Errorf("%+v", a)
		}
	}
	s := " " + strings.Join(got, " ") + " "
	for _, w := range []string{"web/node_modules", "web/.next", "mono/pkgs/ui/node_modules", "rs/target", "py/.venv", "cs/obj", "cs/bin/Debug"} {
		if !strings.Contains(s, " "+w+" ") {
			t.Error("thiếu", w)
		}
	}
	if len(got) != 7 {
		t.Fatal("nhận nhầm:", got)
	}
}

// Xóa node_modules kiểu pnpm: gỡ liên kết nhưng dữ liệu ở đích phải còn nguyên.
func TestDeleteLinksNotTargets(t *testing.T) {
	r, ctx := t.TempDir(), context.Background()
	write(t, filepath.Join(r, "thu-vien", "quan-trong.txt"), 9, 0)
	write(t, filepath.Join(r, "p", "node_modules", ".pnpm", "x", "i.js"), 9, 0)
	if !symlink(t, filepath.Join(r, "thu-vien"), filepath.Join(r, "p", "node_modules", "lib")) {
		return
	}
	symlink(t, filepath.Join(r, "p", "node_modules", ".pnpm", "x"), filepath.Join(r, "p", "node_modules", "x"))
	items, kept := ListTree(ctx, filepath.Join(r, "p", "node_modules"), true)
	if kept != 0 || len(items) != 6 {
		t.Fatalf("%d %+v", kept, items)
	}
	if res := DeleteItems(ctx, filepath.Join(r, "p"), items); len(res.Skips) != 0 || exists(filepath.Join(r, "p", "node_modules")) {
		t.Fatalf("%+v", res)
	}
	if !exists(filepath.Join(r, "thu-vien", "quan-trong.txt")) {
		t.Fatal("đã xóa dữ liệu ở đích của liên kết!")
	}
}

func TestOllama(t *testing.T) {
	r := t.TempDir()
	h := func(c string) string { return strings.Repeat(c, 64) }
	put := func(name string, ds ...string) {
		var l []string
		for _, d := range ds {
			l = append(l, fmt.Sprintf(`{"digest":"sha256:%s","size":1}`, d))
		}
		p := filepath.Join(r, "manifests", filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(`{"config":{"digest":"../../../evil"},"layers":[`+strings.Join(l, ",")+`]}`), 0o644)
	}
	write(t, filepath.Join(r, "blobs", "sha256-"+h("a")), 1000, 0)
	write(t, filepath.Join(r, "blobs", "sha256-"+h("b")), 50, 0)
	write(t, filepath.Join(r, "blobs", "sha256-"+h("c")), 300, 0)
	put("registry.ollama.ai/library/llama3/8b", h("a"), h("b"))
	put("registry.ollama.ai/minh/viet/latest", h("c"), h("b"))
	ms := OllamaModels(r)
	if len(ms) != 2 || ms[0].Name != "llama3:8b" || ms[0].Bytes != 1000 || ms[0].Total != 1050 || ms[1].Name != "minh/viet:latest" {
		t.Fatalf("%+v", ms)
	}
	res := DeleteItems(context.Background(), r, OllamaItems(r, ms[0]))
	if res.Files != 2 || exists(filepath.Join(r, "blobs", "sha256-"+h("a"))) || !exists(filepath.Join(r, "blobs", "sha256-"+h("b"))) {
		t.Fatalf("%+v", res)
	}
}

func TestWatcher(t *testing.T) {
	G := int64(1 << 30)
	at := func(i int, used uint64, app int64) Sample {
		return Sample{T: int64(i) * minute, Used: used << 30, Total: 32 << 30, Apps: []AppRAM{{"Brave", app}}}
	}
	w := &Watcher{}
	n := 0
	for i := range 60 {
		u := uint64(30)
		if i < 3 {
			u = 10
		}
		n += len(w.Add(at(i, u, G), nil))
	}
	if n != 1 {
		t.Fatal("RAM cao kéo dài phải nhắc đúng một lần, được", n)
	}
	w = &Watcher{}
	for i := range 20 { // lúc cao lúc thấp: không làm phiền
		if a := w.Add(at(i, uint64(10+20*(i%2)), G), nil); len(a) != 0 {
			t.Fatal(a)
		}
	}
	w, n = &Watcher{}, 0
	for i := range 170 { // rò rỉ đều
		for _, a := range w.Add(at(i, 10, G+int64(i)*G/50), nil) {
			if !strings.HasPrefix(a.Key, "leak") {
				t.Fatal(a)
			}
			n++
		}
	}
	if n != 1 {
		t.Fatal("rò rỉ", n)
	}
	w = &Watcher{}
	for i := range 170 { // nhảy vọt một lần rồi đứng yên: không phải rò rỉ
		b := G
		if i > 100 {
			b = 5 * G
		}
		if a := w.Add(at(i, 10, b), nil); len(a) != 0 {
			t.Fatal(a)
		}
	}
	s := at(200, 10, G)
	s.Free, s.Temp = map[string][2]uint64{"C:": {9 << 30, 900 << 30}, "D:": {100 << 30, 900 << 30}}, 95
	if a := w.Add(s, []DiskNote{{Name: "X", Text: "lý do"}}); len(a) != 2 {
		t.Fatalf("%+v", a)
	}
}

func TestHistory(t *testing.T) {
	d, now := t.TempDir(), time.Now()
	line := func(ago time.Duration, used int) string {
		return fmt.Sprintf(`{"t":%d,"used":%d,"total":100,"apps":[{"n":"A","b":%d}]}`+"\n", now.Add(-ago).UnixMilli(), used, used)
	}
	os.WriteFile(filepath.Join(d, HistoryFile(now)), []byte(line(2*time.Minute, 40)+line(time.Minute, 60)+`{"t":17`), 0o644)
	ss := ReadHistory(d, now.Add(-10*time.Minute))
	if now.Add(-2*time.Minute).Day() == now.Day() && len(ss) != 2 {
		t.Fatalf("%+v", ss)
	}
	if r := Summarize(ss, 1); len(r.Points) != 1 || r.Points[0][1] != 60 || r.Apps[0].Avg != 50 || r.Apps[0].Max != 60 {
		t.Fatalf("%+v", r)
	}
	if r := Summarize(nil, 10); len(r.Points) != 0 {
		t.Fatal(r)
	}
}

func TestTopApps(t *testing.T) {
	a := TopApps([]AppGroup{{Name: "X", RAM: 5}, {Name: "Y", RAM: 8}, {Name: "X", RAM: 6}, {Name: "nén", Kind: "compressed", RAM: 99}, {Name: "Z", RAM: 1}}, 2)
	if len(a) != 2 || a[0] != (AppRAM{"X", 11}) || a[1] != (AppRAM{"Y", 8}) {
		t.Fatal(a)
	}
}

func TestWearReminder(t *testing.T) {
	disk, day := []DiskNote{{Name: "C:", Text: "còn 14%", Slow: true}}, int64(1440)
	w := &Watcher{}
	first := w.Add(Sample{T: 100 * minute}, disk)
	if len(first) != 1 {
		t.Fatal(first)
	}
	w = &Watcher{} // khởi động lại máy
	w.Seed(first)
	if a := w.Add(Sample{T: (100 + 6*day) * minute}, disk); len(a) != 0 {
		t.Fatal("nhắc lại quá sớm", a)
	}
	if a := w.Add(Sample{T: (100 + 7*day) * minute}, disk); len(a) != 1 {
		t.Fatal("phải nhắc sau một tuần")
	}
}
