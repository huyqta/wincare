//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"wincare/core"
)

type category struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Desc    string `json:"desc"`
	Default bool   `json:"default"`
	Admin   bool   `json:"admin"`
	Warn    string `json:"warn,omitempty"`
	Group   string `json:"group"` // "" = trang Dọn dẹp, "dev" = trang Lập trình
	targets func() []core.Target
}

const day = 24 * time.Hour

func known(id *windows.KNOWNFOLDERID) string { p, _ := windows.KnownFolderPath(id, 0); return p }

var (
	home     = known(windows.FOLDERID_Profile)
	local    = known(windows.FOLDERID_LocalAppData)
	roaming  = known(windows.FOLDERID_RoamingAppData)
	progData = known(windows.FOLDERID_ProgramData)
)

// protectedDirs: không bao giờ được dọn chính nó hay thư mục cha của nó.
func protectedDirs() []string {
	return []string{home, local, roaming, progData, winDir, sysDir,
		known(windows.FOLDERID_ProgramFiles), known(windows.FOLDERID_ProgramFilesX86), known(windows.FOLDERID_Desktop),
		known(windows.FOLDERID_Documents), known(windows.FOLDERID_Downloads), known(windows.FOLDERID_Pictures),
		known(windows.FOLDERID_Videos), known(windows.FOLDERID_Music), os.Getenv("OneDrive")}
}

// under tạo danh sách mục tiêu từ các mẫu đường dẫn, có hỗ trợ ký tự *.
func under(minAge time.Duration, globs ...string) func() []core.Target {
	return func() []core.Target {
		var ts []core.Target
		for _, g := range globs {
			if !filepath.IsAbs(g) {
				continue
			}
			ms, _ := filepath.Glob(g)
			for _, m := range ms {
				ts = append(ts, core.Target{Root: m, MinAge: minAge})
			}
		}
		return ts
	}
}

func files(minAge time.Duration, root string, patterns ...string) core.Target {
	return core.Target{Root: root, Patterns: patterns, Flat: true, MinAge: minAge}
}

func browserCache() []core.Target {
	var globs []string
	for _, b := range []string{`Google\Chrome\User Data`, `Microsoft\Edge\User Data`, `BraveSoftware\Brave-Browser\User Data`, `CocCoc\Browser\User Data`, `Vivaldi\User Data`} {
		for _, prof := range []string{"Default", "Profile *"} {
			for _, c := range []string{"Cache", "Code Cache", "GPUCache"} {
				globs = append(globs, filepath.Join(local, b, prof, c))
			}
		}
	}
	return under(0, append(globs, filepath.Join(local, `Mozilla\Firefox\Profiles\*\cache2`))...)()
}

var categories = []category{
	{ID: "temp", Name: "File tạm của bạn", Desc: "Thư mục %TEMP%, chỉ xóa thứ cũ hơn 24 giờ", Default: true,
		targets: func() []core.Target { return []core.Target{{Root: longPath(os.TempDir()), MinAge: day}} }},
	{ID: "browser", Name: "Bộ nhớ đệm trình duyệt", Desc: "Chrome, Edge, Brave, Cốc Cốc, Vivaldi, Firefox. Giữ nguyên mật khẩu, cookie, lịch sử", Default: true, targets: browserCache},
	{ID: "thumbs", Name: "Ảnh thu nhỏ", Desc: "Windows tự tạo lại khi bạn mở thư mục ảnh", Default: true,
		targets: func() []core.Target {
			return []core.Target{files(0, filepath.Join(local, `Microsoft\Windows\Explorer`), "thumbcache_*.db", "iconcache_*.db")}
		}},
	{ID: "crash", Name: "Báo cáo lỗi ứng dụng", Desc: "Dữ liệu ghi lại khi một ứng dụng bị treo hoặc thoát đột ngột", Default: true,
		targets: under(7*day, filepath.Join(local, "CrashDumps"), filepath.Join(local, `Microsoft\Windows\WER\ReportArchive`), filepath.Join(local, `Microsoft\Windows\WER\ReportQueue`))},
	{ID: "shader", Name: "Bộ đệm đồ họa", Desc: "Shader của DirectX, NVIDIA, AMD. Game có thể tải chậm hơn ở lần mở đầu", Default: false,
		targets: under(0, filepath.Join(local, "D3DSCache"), filepath.Join(local, `NVIDIA\DXCache`), filepath.Join(local, `NVIDIA\GLCache`), filepath.Join(local, `AMD\DxCache`), filepath.Join(local, `AMD\DxcCache`))},
	{ID: "appcache", Name: "Bộ đệm ứng dụng", Desc: "Discord, Slack, VS Code. Nên đóng các ứng dụng này trước", Default: false,
		targets: under(0, filepath.Join(roaming, `discord\Cache`), filepath.Join(roaming, `discord\Code Cache`), filepath.Join(roaming, `Slack\Cache`), filepath.Join(roaming, `Slack\Code Cache`),
			filepath.Join(roaming, `Code\Cache`), filepath.Join(roaming, `Code\CachedData`), filepath.Join(roaming, `Code\CachedExtensionVSIXs`))},
	{ID: "npm", Group: "dev", Name: "npm, Yarn, pnpm", Desc: "Gói Node.js đã tải. Lần cài sau phải tải lại",
		targets: under(0, filepath.Join(local, `npm-cache\_cacache`), filepath.Join(local, `Yarn\Cache`), filepath.Join(local, `pnpm-cache`))},
	{ID: "pip", Group: "dev", Name: "pip, uv", Desc: "Gói Python đã tải",
		targets: under(0, filepath.Join(local, `pip\Cache`), filepath.Join(local, `uv\cache`))},
	{ID: "cargo", Group: "dev", Name: "Cargo (Rust)", Desc: "Thư viện Rust đã tải và mã nguồn giải nén. Không đụng tới công cụ đã cài",
		targets: under(0, filepath.Join(env("CARGO_HOME", filepath.Join(home, ".cargo")), `registry\cache`), filepath.Join(env("CARGO_HOME", filepath.Join(home, ".cargo")), `registry\src`))},
	{ID: "nuget", Group: "dev", Name: "NuGet (.NET)", Desc: "Gói .NET đã tải. Dự án phải chạy dotnet restore lại", Warn: "Dự án .NET sẽ báo thiếu gói cho tới khi bạn chạy dotnet restore.",
		targets: under(0, env("NUGET_PACKAGES", filepath.Join(home, `.nuget\packages`)), filepath.Join(local, `NuGet\v3-cache`))},
	{ID: "gobuild", Group: "dev", Name: "Go", Desc: "Kết quả biên dịch tạm của Go", targets: under(0, env("GOCACHE", filepath.Join(local, "go-build")))},
	{ID: "gradle", Group: "dev", Name: "Gradle (Java, Android)", Desc: "Thư viện đã tải và bộ đệm biên dịch",
		targets: under(0, filepath.Join(env("GRADLE_USER_HOME", filepath.Join(home, ".gradle")), "caches"))},
	{ID: "wintemp", Name: "File tạm của Windows", Desc: `Thư mục Windows\Temp, chỉ xóa thứ cũ hơn 24 giờ`, Default: true, Admin: true,
		targets: under(day, filepath.Join(winDir, "Temp"))},
	{ID: "delivery", Name: "Bộ đệm phân phối cập nhật", Desc: "Bản cập nhật giữ lại để chia sẻ cho máy khác trong mạng", Default: true, Admin: true,
		targets: under(0, filepath.Join(winDir, `ServiceProfiles\NetworkService\AppData\Local\Microsoft\Windows\DeliveryOptimization\Cache`))},
	{ID: "wer", Name: "Báo cáo lỗi hệ thống", Desc: "Hàng đợi Windows Error Reporting, cũ hơn 7 ngày", Default: true, Admin: true,
		targets: under(7*day, filepath.Join(progData, `Microsoft\Windows\WER\ReportArchive`), filepath.Join(progData, `Microsoft\Windows\WER\ReportQueue`))},
	{ID: "logs", Name: "Nhật ký bảo trì Windows", Desc: "Log CBS và DISM cũ hơn 14 ngày", Default: false, Admin: true,
		targets: func() []core.Target {
			return []core.Target{files(14*day, filepath.Join(winDir, `Logs\CBS`), "*.log", "*.cab"), files(14*day, filepath.Join(winDir, `Logs\DISM`), "*.log")}
		}},
	{ID: "wu", Name: "Bản cập nhật đã tải về", Desc: "Cũ hơn 14 ngày", Default: false, Admin: true, Warn: "Nếu có bản cập nhật đang chờ cài, Windows sẽ tải lại từ đầu.",
		targets: under(14*day, filepath.Join(winDir, `SoftwareDistribution\Download`))},
	{ID: "dumps", Name: "File dump màn hình xanh", Desc: "MEMORY.DMP và Minidump", Default: false, Admin: true, Warn: "Giữ lại nếu bạn đang tìm nguyên nhân máy bị màn hình xanh.",
		targets: func() []core.Target {
			return []core.Target{files(0, winDir, "memory.dmp"), files(0, filepath.Join(winDir, "Minidump"), "*.dmp")}
		}},
	{ID: "recycle", Name: "Thùng rác", Desc: "Thùng rác của tài khoản này trên mọi ổ đĩa", Default: false, Warn: "File trong thùng rác sẽ mất vĩnh viễn."},
}

// longPath đổi C:\Users\NGUYEN~1\... thành tên đầy đủ để so sánh chính xác.
func longPath(p string) string {
	in, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return p
	}
	buf := make([]uint16, 1024)
	if n, err := windows.GetLongPathName(in, &buf[0], uint32(len(buf))); err != nil || n == 0 || int(n) > len(buf) {
		return p
	}
	return windows.UTF16ToString(buf)
}

func (c category) targetsSafe() []core.Target {
	var ok []core.Target
	prot := protectedDirs()
	for _, t := range c.targets() {
		// Mẫu theo tên file (thumbcache, dump) nhắm đúng file nên không cần chốt này.
		if len(t.Patterns) > 0 || core.SafeRoot(t.Root, prot) == nil {
			ok = append(ok, t)
		}
	}
	return ok
}

func findCategory(id string) (category, error) {
	for _, c := range categories {
		if c.ID == id {
			return c, nil
		}
	}
	return category{}, errors.New("Hạng mục không tồn tại")
}

// listCategory trả về danh sách chính xác, chia theo thư mục gốc.
func listCategory(ctx context.Context, c category) []fileGroup {
	var out []fileGroup
	add := func(root string, items []core.Item) {
		if len(items) > 0 {
			out = append(out, fileGroup{Name: c.Name, Root: root, items: items})
		}
	}
	if c.ID == "recycle" {
		for _, root := range recycleRoots() {
			add(root, listRecycle(ctx, root))
		}
		return out
	}
	for _, t := range c.targetsSafe() {
		add(t.Root, core.ListTarget(ctx, t))
	}
	return out
}

// scanCategory chỉ đọc, dùng để hiện dung lượng.
func scanCategory(ctx context.Context, id string) (core.Stats, error) {
	c, err := findCategory(id)
	if err != nil {
		return core.Stats{}, err
	}
	var sum core.Stats
	if id == "recycle" {
		for _, g := range listCategory(ctx, c) {
			for _, it := range g.items {
				if !it.Dir {
					sum.Files++
					sum.Bytes += it.Size
				}
			}
		}
		return sum, nil
	}
	for _, t := range c.targetsSafe() {
		s := core.ScanTarget(ctx, t)
		sum.Bytes, sum.Files, sum.Skipped = sum.Bytes+s.Bytes, sum.Files+s.Files, sum.Skipped+s.Skipped
	}
	return sum, nil
}

// ---------- Thùng rác ----------

// Không dùng SHEmptyRecycleBin vì nó xóa tất cả, kể cả thứ vừa được bỏ vào sau
// khi bạn duyệt. Thay vào đó đọc trực tiếp từng mục của tài khoản hiện tại.
func recycleRoots() []string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range drives() {
		if d.Cloud {
			continue // thùng rác của ổ trên mây do dịch vụ đó quản lý
		}
		out = append(out, d.Path+`$Recycle.Bin\`+u.User.Sid.String())
	}
	return out
}

// listRecycle ghép mỗi cặp $I (bản ghi) và $R (nội dung) với tên file gốc.
func listRecycle(ctx context.Context, root string) []core.Item {
	var out []core.Item
	orig := map[string]string{}
	name := func(r string) string {
		if n, ok := orig[r]; ok {
			return n
		}
		n := ""
		if b, err := os.ReadFile(filepath.Join(root, "$I"+strings.TrimPrefix(r, "$R"))); err == nil {
			n = recycleName(b)
		}
		orig[r] = n
		return n
	}
	items := core.ListTarget(ctx, core.Target{Root: root})
	whole := map[string]bool{} // mục $R nằm trọn vẹn trong danh sách
	for _, it := range items {
		whole[it.Rel] = true
	}
	for _, it := range items {
		top, rest, _ := strings.Cut(it.Rel, `\`)
		switch {
		case strings.HasPrefix(top, "$R"):
			if n := name(top); n != "" {
				it.Shown = filepath.Join(n, rest)
			}
		case strings.HasPrefix(top, "$I") && rest == "" && !it.Dir:
			it.After = "$R" + strings.TrimPrefix(top, "$I")
			if _, err := os.Lstat(filepath.Join(root, it.After)); err == nil && !whole[it.After] {
				continue // nội dung không xóa trọn được thì giữ cả bản ghi
			}
			if n := name(it.After); n != "" {
				// Đặt "bên trong" mục gốc: bỏ chọn mục gốc là giữ luôn bản ghi.
				it.Shown = n + `\(bản ghi thùng rác)`
			}
		default:
			continue // desktop.ini và file lạ: để yên
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Display() < out[j].Display() })
	return out
}

// recycleName đọc đường dẫn gốc trong file $I (định dạng Windows Vista đến 11).
func recycleName(b []byte) string {
	if len(b) < 28 {
		return ""
	}
	if binary.LittleEndian.Uint64(b) == 2 {
		b = b[28:]
	} else {
		b = b[24:]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return windows.UTF16ToString(u)
}
