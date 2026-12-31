package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func write(t *testing.T, p string, n int, age time.Duration) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(-age)
	os.Chtimes(p, ts, ts)
}

// symlink trả false khi máy không cho tạo (Windows đòi quyền quản trị hoặc
// Developer Mode); khi đó phần kiểm tra liên kết được bỏ qua thay vì báo hỏng.
func symlink(t *testing.T, to, at string) bool {
	if err := os.Symlink(to, at); err != nil || !exists(at) {
		t.Log("bỏ qua phần symlink:", err)
		return false
	}
	return true
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestCleanTarget(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "tmp"), filepath.Join(base, "docs")
	day := 24 * time.Hour
	write(t, filepath.Join(root, "old.tmp"), 100, 3*day)
	write(t, filepath.Join(root, "a", "b", "old2.tmp"), 50, 3*day)
	write(t, filepath.Join(root, "new.tmp"), 10, time.Minute)
	write(t, filepath.Join(outside, "quan-trong.txt"), 7, 30*day)
	symlink(t, outside, filepath.Join(root, "link"))
	tg := Target{Root: root, MinAge: day}
	if s := ScanTarget(context.Background(), tg); s.Bytes != 150 || s.Files != 2 {
		t.Fatalf("scan %+v", s)
	}
	items := ListTarget(context.Background(), tg)
	if !exists(filepath.Join(root, "old.tmp")) {
		t.Fatal("liệt kê mà lại xóa")
	}
	if s := DeleteItems(context.Background(), root, items); s.Bytes != 150 || s.Files != 2 {
		t.Fatalf("clean %+v", s)
	}
	if !exists(filepath.Join(root, "new.tmp")) || !exists(root) {
		t.Fatal("xóa nhầm file mới hoặc thư mục gốc")
	}
	if !exists(filepath.Join(outside, "quan-trong.txt")) {
		t.Fatal("đi theo symlink ra ngoài!")
	}
	// Gốc là symlink: không đụng tới.
	link := filepath.Join(base, "rootlink")
	symlink(t, outside, link)
	if s := ListTarget(context.Background(), Target{Root: link}); len(s) != 0 {
		t.Fatal("dọn qua symlink gốc")
	}
}

func TestPatternsFlat(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "thumbcache_1.db"), 5, 0)
	write(t, filepath.Join(root, "keep.db"), 5, 0)
	write(t, filepath.Join(root, "sub", "thumbcache_2.db"), 5, 0)
	s := DeleteItems(context.Background(), root, ListTarget(context.Background(), Target{Root: root, Patterns: []string{"thumbcache_*.db"}, Flat: true}))
	if s.Files != 1 || !exists(filepath.Join(root, "keep.db")) || !exists(filepath.Join(root, "sub", "thumbcache_2.db")) {
		t.Fatalf("%+v", s)
	}
}

func TestTree(t *testing.T) {
	root := t.TempDir()
	for i := range 300 {
		write(t, filepath.Join(root, "big", string(rune('a'+i%26)), time.Duration(i).String()), 10+i, 0)
	}
	write(t, filepath.Join(root, "one.bin"), 2<<20, 0)
	write(t, filepath.Join(root, "big", "two.bin"), 3<<20, 0)
	var p Progress
	a, err := Analyze(context.Background(), root, 1, &p)
	small := int64(300*10 + 299*150)
	if err != nil || a.Root.Files != 302 || a.Root.Bytes != 5<<20+small {
		t.Fatalf("%+v %v", a.Root, err)
	}
	if len(a.Largest) != 1 || a.Largest[0].Name != "two.bin" {
		t.Fatalf("%+v", a.Largest)
	}
	v := a.View(root, 3)
	if v == nil || v.Kids[0].Name != "big" || v.Kids[0].Bytes != 3<<20+small || v.Kids[0].Kids[0].Name != "two.bin" {
		t.Fatalf("%+v", v)
	}
	var sum int64
	for _, k := range v.Kids[0].Kids {
		sum += k.Bytes
	}
	if sum != v.Kids[0].Bytes { // phần gộp phải bù đủ, tổng không được hụt
		t.Fatal("tổng các phần không bằng thư mục cha", sum)
	}
	if s := a.View(filepath.Join(root, "BIG", "A"), 2); s == nil || s.Name != "a" || s.Files != 12 {
		t.Fatalf("%+v", s)
	}
	if a.View(filepath.Join(root, "khong-co"), 2) != nil {
		t.Fatal("tìm thấy thư mục không tồn tại")
	}
}

func TestSafeRoot(t *testing.T) {
	prot := []string{`C:\Users\An`, `C:\Windows`, `C:\Users\An\AppData\Local`}
	for p, ok := range map[string]bool{
		`C:\Users\An\AppData\Local\Temp`: true, `C:\Windows\Temp`: true, `D:\Temp`: true,
		`C:\`: false, `C:`: false, ``: false, `C:\Users`: false, `c:\users\an\`: false,
		`C:\Windows`: false, `C:\Users\An\AppData`: false, `C:\Temp\..\Windows`: false, `Temp`: false,
	} {
		if got := SafeRoot(p, prot) == nil; got != ok {
			t.Errorf("%q: %v", p, got)
		}
	}
}

func TestFindExe(t *testing.T) {
	stat := func(p string) ExeState {
		switch p {
		case `C:\Program Files\App\a.exe`:
			return ExeFound
		}
		if p[0] == 'E' {
			return ExeUnknown
		}
		return ExeMissing
	}
	for cmd, want := range map[string]ExeState{
		`"C:\Program Files\App\a.exe" /x`: ExeFound, `C:\Program Files\App\a.exe -s`: ExeFound,
		`C:\Gone\b.exe`: ExeMissing, `"C:\Gone\b.exe" --min`: ExeMissing, `rundll32.exe foo`: ExeUnknown,
		`E:\usb\c.exe`: ExeUnknown, ``: ExeUnknown, `"C:\Gone\x.dll"`: ExeUnknown, `MsiExec.exe /X{1}`: ExeUnknown,
	} {
		if _, got := FindExe(cmd, stat); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
}

func TestRemovePathEntry(t *testing.T) {
	if s, ok := RemovePathEntry(`A;B;;C;B`, `B`); s != `A;;C;B` || !ok {
		t.Fatal(s)
	}
	if s, ok := RemovePathEntry(`A;B`, `X`); s != `A;B` || ok {
		t.Fatal(s)
	}
}

func paths(root string, items []Item) string {
	s := ""
	for _, i := range items {
		s += filepath.ToSlash(i.Rel)
		if i.Dir {
			s += "/"
		}
		s += " "
	}
	return s
}

// Danh sách đã duyệt là giới hạn tuyệt đối cho việc xóa.
func TestOnlyApprovedIsDeleted(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	old := 48 * time.Hour
	write(t, filepath.Join(root, "a", "1.tmp"), 10, old)
	write(t, filepath.Join(root, "a", "2.tmp"), 10, old)
	write(t, filepath.Join(root, "b", "x.tmp"), 10, old)
	write(t, filepath.Join(root, "b", "moi.txt"), 10, 0)
	write(t, filepath.Join(root, "c", "d", "y.tmp"), 10, old)
	for _, d := range []string{"a", "b", "c/d", "c"} {
		ts := time.Now().Add(-old)
		os.Chtimes(filepath.Join(root, d), ts, ts)
	}
	items := ListTarget(ctx, Target{Root: root, MinAge: 24 * time.Hour})
	// b không được liệt kê vì còn chứa file mới.
	if got := paths(root, items); got != "a/ a/1.tmp a/2.tmp b/x.tmp c/ c/d/ c/d/y.tmp " {
		t.Fatal(got)
	}
	ok := Approved(items, []string{filepath.Join(root, "a", "2.tmp"), filepath.Join(root, "c")})
	if got := paths(root, ok); got != "a/1.tmp b/x.tmp " {
		t.Fatal(got)
	}
	// Sau khi duyệt: một file xuất hiện thêm, một file bị sửa.
	write(t, filepath.Join(root, "a", "3.tmp"), 10, old)
	write(t, filepath.Join(root, "b", "x.tmp"), 11, old)
	r := DeleteItems(ctx, root, ok)
	if r.Files != 1 || len(r.Skips) != 1 || r.Dirs != 0 {
		t.Fatalf("%+v", r)
	}
	for _, f := range []string{"a/2.tmp", "a/3.tmp", "b/x.tmp", "b/moi.txt", "c/d/y.tmp"} {
		if !exists(filepath.Join(root, f)) {
			t.Fatal("xóa ngoài danh sách duyệt: " + f)
		}
	}
	if exists(filepath.Join(root, "a/1.tmp")) {
		t.Fatal("chưa xóa mục đã duyệt")
	}
}

func TestAfter(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	write(t, filepath.Join(root, "$I1"), 3, 0)
	write(t, filepath.Join(root, "$R1"), 3, 0)
	items := ListTarget(ctx, Target{Root: root})
	items[0].After = "$R1"
	if r := DeleteItems(ctx, root, items[:1]); r.Files != 0 {
		t.Fatal("xóa bản ghi khi nội dung còn")
	}
	if r := DeleteItems(ctx, root, items); r.Files != 2 {
		t.Fatalf("%+v", r)
	}
}

func TestListPath(t *testing.T) {
	root, ctx := t.TempDir(), context.Background()
	write(t, filepath.Join(root, "x", "1"), 5, 0)
	write(t, filepath.Join(root, "x", "y", "2"), 5, 0)
	write(t, filepath.Join(root, "z"), 5, 0)
	items, kept := ListPath(ctx, filepath.Join(root, "x"))
	if got := paths(root, items); got != "x/ x/1 x/y/ x/y/2 " || kept != 0 {
		t.Fatal(got, kept)
	}
	if got := paths(root, Topmost(items)); got != "x/ " {
		t.Fatal(got)
	}
	if got := paths(root, Topmost(Approved(items, []string{filepath.Join(root, "x", "1")}))); got != "x/y/ " {
		t.Fatal(got)
	}
	if !Unchanged(ctx, items[0], items) {
		t.Fatal("chưa đổi mà báo đổi")
	}
	write(t, filepath.Join(root, "x", "y", "3"), 5, 0)
	if Unchanged(ctx, items[0], items) {
		t.Fatal("không phát hiện file mới")
	}
	if one, _ := ListPath(ctx, filepath.Join(root, "z")); paths(root, one) != "z " {
		t.Fatal(one)
	}
	if !symlink(t, root, filepath.Join(root, "x", "link")) {
		return
	}
	items, kept = ListPath(ctx, filepath.Join(root, "x"))
	if got := paths(root, items); got != "x/1 x/y/ x/y/2 x/y/3 " || kept != 1 {
		t.Fatal(got, kept)
	}
}

func TestDeletable(t *testing.T) {
	prot := []string{`C:\Users\An`, `C:\Windows`}
	deny := []string{`C:\Windows`, `C:\Program Files`}
	for p, ok := range map[string]bool{
		`C:\Users\An\Videos\a.mp4`: true, `D:\Game`: true, `C:\Windows`: false, `C:\Windows\System32\x.dll`: false,
		`C:\Program Files\App`: false, `C:\Users`: false, `C:\Users\An`: false, `C:\pagefile.sys`: false, `D:\System Volume Information\x`: false,
		`C:\$Recycle.Bin\S-1`: false, `C:\Program Files Cu`: true, `C:\`: false, `C:\Recovery`: false, `D:\Phim\pagefile.sys`: true,
	} {
		if got := Deletable(p, prot, deny) == nil; got != ok {
			t.Errorf("%q: %v", p, got)
		}
	}
}
