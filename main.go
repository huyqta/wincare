//go:build windows

// WinCare: công cụ chăm sóc máy tính Windows, một file exe duy nhất.
//
// Chương trình chạy thành hai tiến trình từ cùng một file:
//   - phần lõi: máy chủ nội bộ, giữ quyền quản trị nếu được cấp;
//   - cửa sổ (-window): chỉ hiển thị, luôn chạy quyền thường khi có thể.
//
// Thư viện bọc WebView2 thoát cả chương trình khi khởi tạo lỗi, và tiến trình
// quản trị là nơi dễ gặp lỗi đó. Tách ra thì cửa sổ hỏng không kéo theo phần
// lõi, và phần lõi còn thử được cách hiển thị khác.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const windowStartLimit = 30 * time.Second

func fatal(msg string) {
	log.Print(msg)
	t, _ := windows.UTF16PtrFromString(msg)
	c, _ := windows.UTF16PtrFromString("WinCare")
	windows.MessageBox(0, t, c, windows.MB_ICONERROR|windows.MB_SETFOREGROUND)
	os.Exit(1)
}

func logDir() string { return filepath.Join(local, "WinCare") }

// startLog ghi cả log thường lẫn thông tin khi chương trình sập. Mở qua os.Root
// để tiến trình quản trị không bị dẫn đi ghi vào file khác bằng symlink.
func startLog(name string) {
	os.MkdirAll(logDir(), 0o755)
	if fi, err := os.Lstat(logDir()); err != nil || fi.Mode().Type() != os.ModeDir {
		return
	}
	root, err := os.OpenRoot(logDir())
	if err != nil {
		return
	}
	defer root.Close()
	mode := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := root.Stat(name); err == nil && fi.Size() > 1<<20 {
		mode = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := root.OpenFile(name, mode, 0o644)
	if err != nil {
		return
	}
	log.SetOutput(f)
	debug.SetCrashOutput(f, debug.CrashOptions{})
	v := windows.RtlGetVersion()
	log.Printf("--- WinCare %s, Windows %d.%d.%d, quyền quản trị: %v", version, v.MajorVersion, v.MinorVersion, v.BuildNumber, isAdmin)
}

func main() {
	runtime.LockOSThread() // cửa sổ Win32 phải nằm trên đúng một luồng
	addr := flag.String("serve", "", "chỉ chạy máy chủ (dành cho phát triển), ví dụ 127.0.0.1:8765")
	tok := flag.String("token", "", "token cố định khi dùng -serve")
	win := flag.String("window", "", "địa chỉ cần hiển thị (WinCare tự dùng)")
	profile := flag.String("profile", "WebView", "thư mục dữ liệu WebView2 (WinCare tự dùng)")
	mon := flag.Bool("monitor", false, "chạy theo dõi nền ở khay hệ thống")
	flag.Parse()
	if *mon {
		runMonitor()
		return
	}

	if *win != "" {
		startLog("window.log")
		showWindow(*win, filepath.Join(logDir(), filepath.Base(*profile)))
		return
	}
	if *addr != "" {
		host, token, err := serve(*addr, *tok)
		if err != nil {
			fatal(err.Error())
		}
		tickets.fixed = token
		fmt.Printf("http://%s/#%s\n", host, token)
		select {}
	}
	startLog("wincare.log")
	host, _, err := serve("127.0.0.1:0", "")
	if err != nil {
		fatal("Không khởi động được WinCare: " + err.Error())
	}
	go refreshMonitor()
	supervise(host)
}

// child là tiến trình cửa sổ đang chạy.
var child struct {
	sync.Mutex
	h windows.Handle
}

func killChild() {
	child.Lock()
	defer child.Unlock()
	if child.h != 0 {
		windows.TerminateProcess(child.h, 0)
	}
}

type way struct {
	name  string
	start func(url string) (windows.Handle, error) // handle 0 = không theo dõi được tiến trình
}

func supervise(host string) {
	quit = func() { killChild(); os.Exit(0) }
	exe, err := os.Executable()
	if err != nil {
		fatal("Không xác định được vị trí WinCare.exe")
	}
	ways := []way{{"cửa sổ", func(url string) (windows.Handle, error) { return spawn(exe, 0, "-window", url) }}}
	if isAdmin {
		ways = []way{
			{"cửa sổ quyền thường", func(url string) (windows.Handle, error) {
				t, err := shellToken()
				if err != nil {
					return 0, err
				}
				defer t.Close()
				return spawn(exe, t, "-window", url)
			}},
			{"cửa sổ quyền quản trị", func(url string) (windows.Handle, error) {
				return spawn(exe, 0, "-window", url, "-profile", "WebViewAdmin")
			}},
		}
	}
	ways = append(ways, way{"Edge", startEdge}, way{"trình duyệt mặc định", func(url string) (windows.Handle, error) {
		return 0, shellRun("open", url, "")
	}})

	for _, w := range ways {
		ticket := tickets.issue()
		log.Printf("mở giao diện bằng: %s", w.name)
		h, err := w.start("http://" + host + "/#" + ticket)
		if err != nil {
			log.Printf("không mở được: %v", err)
			continue
		}
		child.Lock()
		child.h = h
		child.Unlock()
		if !waitTicket(ticket, h) {
			log.Printf("giao diện không kết nối được, %s", exitText(h))
			killChild()
			continue
		}
		log.Print("giao diện đã kết nối")
		if h == 0 {
			waitIdle()
			log.Print("giao diện đã đóng")
			return
		}
		windows.WaitForSingleObject(h, windows.INFINITE)
		var code uint32
		windows.GetExitCodeProcess(h, &code)
		if code == 0 {
			return // người dùng đóng cửa sổ
		}
		log.Printf("cửa sổ thoát bất thường, %s", exitText(h))
	}
	fatal("Không mở được giao diện WinCare.\n\nHãy cài hoặc sửa Microsoft Edge WebView2 Runtime rồi chạy lại. Chi tiết lỗi nằm trong thư mục:\n" + logDir())
}

func exitText(h windows.Handle) string {
	var code uint32
	if h == 0 || windows.GetExitCodeProcess(h, &code) != nil {
		return "không rõ mã thoát"
	}
	if code == 259 {
		return "tiến trình còn chạy nhưng không phản hồi"
	}
	return fmt.Sprintf("mã thoát 0x%X", code)
}

// waitTicket chờ trang web đổi vé lấy token, dấu hiệu giao diện đã thực sự chạy.
func waitTicket(ticket string, h windows.Handle) bool {
	end := time.Now().Add(windowStartLimit)
	for time.Now().Before(end) {
		if tickets.used(ticket) {
			return true
		}
		if h != 0 {
			if r, _ := windows.WaitForSingleObject(h, 100); r == windows.WAIT_OBJECT_0 {
				return tickets.used(ticket)
			}
		} else {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return false
}

// waitIdle: không theo dõi được tiến trình trình duyệt thì dựa vào nhịp gọi API.
func waitIdle() {
	for range time.Tick(2 * time.Second) {
		lastSeen.Lock()
		t := lastSeen.t
		lastSeen.Unlock()
		if time.Since(t) > 90*time.Second {
			return
		}
	}
}

func edgePath() string {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
		p := filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`)
		if _, err := os.Stat(p); base != "" && err == nil {
			return p
		}
	}
	return ""
}

func startEdge(url string) (windows.Handle, error) {
	edge := edgePath()
	if edge == "" {
		return 0, os.ErrNotExist
	}
	args := []string{"--app=" + url, "--user-data-dir=" + filepath.Join(logDir(), "Edge"), "--no-first-run"}
	if isAdmin {
		if t, err := shellToken(); err == nil {
			defer t.Close()
			if h, err := spawn(edge, t, args...); err == nil {
				windows.CloseHandle(h)
				return 0, nil
			}
		}
	}
	return 0, exec.Command(edge, args...).Start()
}

// ---------- Tạo tiến trình ----------

var procCreateProcessWithToken = advapi.NewProc("CreateProcessWithTokenW")

// shellToken lấy quyền của Explorer, tức quyền thường của người đang đăng nhập.
func shellToken() (windows.Token, error) {
	hwnd := windows.GetShellWindow()
	if hwnd == 0 {
		return 0, fmt.Errorf("không tìm thấy Explorer")
	}
	var pid uint32
	windows.GetWindowThreadProcessId(hwnd, &pid)
	p, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(p)
	var t, dup windows.Token
	if err := windows.OpenProcessToken(p, windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY, &t); err != nil {
		return 0, err
	}
	defer t.Close()
	const access = windows.TOKEN_QUERY | windows.TOKEN_ASSIGN_PRIMARY | windows.TOKEN_DUPLICATE | windows.TOKEN_ADJUST_DEFAULT | windows.TOKEN_ADJUST_SESSIONID
	err = windows.DuplicateTokenEx(t, access, nil, windows.SecurityImpersonation, windows.TokenPrimary, &dup)
	return dup, err
}

// spawn chạy một chương trình; token khác 0 thì chạy với quyền của token đó.
func spawn(exe string, token windows.Token, args ...string) (windows.Handle, error) {
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	cmd, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{exe}, args...)))
	if err != nil {
		return 0, err
	}
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if token == 0 {
		err = windows.CreateProcess(app, cmd, nil, nil, false, 0, nil, nil, &si, &pi)
	} else {
		var env *uint16
		if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
			return 0, err
		}
		defer windows.DestroyEnvironmentBlock(env)
		cwd, _ := windows.UTF16PtrFromString(winDir)
		r, _, e := procCreateProcessWithToken.Call(uintptr(token), 0, uintptr(unsafe.Pointer(app)), uintptr(unsafe.Pointer(cmd)),
			windows.CREATE_UNICODE_ENVIRONMENT, uintptr(unsafe.Pointer(env)), uintptr(unsafe.Pointer(cwd)),
			uintptr(unsafe.Pointer(&si)), uintptr(unsafe.Pointer(&pi)))
		if err = nil; r == 0 {
			err = e
		}
	}
	if err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}
