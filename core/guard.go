package core

import (
	"errors"
	"strings"
)

func norm(p string) string {
	p = strings.ToLower(strings.ReplaceAll(p, "/", `\`))
	return strings.TrimRight(p, `\`)
}

// isAbsWin: chỉ nhận dạng X:\...
func isAbsWin(p string) bool {
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/') &&
		(p[0]|0x20) >= 'a' && (p[0]|0x20) <= 'z'
}

// SafeRoot từ chối dọn một thư mục nếu nó là gốc ổ đĩa, hoặc trùng/chứa một
// thư mục quan trọng. Phòng khi biến môi trường như %TEMP% bị đặt sai.
func SafeRoot(root string, protected []string) error {
	if !isAbsWin(root) || strings.Contains(root, "..") {
		return errors.New("đường dẫn không hợp lệ")
	}
	r := norm(root)
	if len(r) <= 2 {
		return errors.New("không dọn cả ổ đĩa")
	}
	for _, p := range protected {
		if p = norm(p); p != "" && (p == r || strings.HasPrefix(p, r+`\`)) {
			return errors.New("thư mục này chứa dữ liệu quan trọng")
		}
	}
	return nil
}

// Deletable quyết định người dùng có được chọn xóa một đường dẫn hay không.
func Deletable(path string, protected, forbidden []string) error {
	if err := SafeRoot(path, protected); err != nil {
		return err
	}
	p := norm(path)
	for _, f := range forbidden {
		if f = norm(f); f != "" && (p == f || strings.HasPrefix(p, f+`\`)) {
			return errors.New("thuộc Windows hoặc phần mềm đã cài, hãy gỡ trong mục Ứng dụng")
		}
	}
	// Thành phần đầu tiên sau ổ đĩa: file và thư mục khởi động của Windows.
	first, _, _ := strings.Cut(p[3:], `\`)
	switch first {
	case "pagefile.sys", "hiberfil.sys", "swapfile.sys", "dumpstack.log", "dumpstack.log.tmp", "bootmgr", "bootnxt",
		"boot", "efi", "recovery", "system volume information", "$recycle.bin", "$winreagent":
		return errors.New("Windows đang cần mục này")
	}
	return nil
}

type ExeState int

const (
	ExeUnknown ExeState = iota // không đủ căn cứ để kết luận
	ExeFound
	ExeMissing
)

// FindExe tách file .exe khỏi một dòng lệnh trong registry và cho biết nó còn
// tồn tại không. stat trả ExeUnknown khi không đọc được (thiếu quyền, ổ rời).
func FindExe(cmd string, stat func(string) ExeState) (string, ExeState) {
	s := strings.TrimSpace(cmd)
	if s == "" {
		return "", ExeUnknown
	}
	if s[0] == '"' {
		s = s[1:]
		if i := strings.IndexByte(s, '"'); i >= 0 {
			s = s[:i]
		}
		if !isAbsWin(s) || !strings.HasSuffix(strings.ToLower(s), ".exe") {
			return s, ExeUnknown
		}
		return s, stat(s)
	}
	if !isAbsWin(s) {
		return s, ExeUnknown
	}
	// Đường dẫn không có ngoặc kép có thể chứa dấu cách: thử từng ".exe".
	low, from, first, state := strings.ToLower(s), 0, "", ExeUnknown
	for {
		i := strings.Index(low[from:], ".exe")
		if i < 0 {
			return first, state
		}
		end := from + i + 4
		from = end
		if end < len(s) && s[end] != ' ' && s[end] != ',' {
			continue
		}
		p := s[:end]
		st := stat(p)
		if st == ExeFound {
			return p, ExeFound
		}
		if first == "" {
			first, state = p, st
		} else if st == ExeUnknown {
			state = ExeUnknown
		}
	}
}

// RemovePathEntry bỏ đúng một mục khỏi chuỗi PATH, giữ nguyên các mục còn lại.
func RemovePathEntry(path, entry string) (string, bool) {
	parts, out, done := strings.Split(path, ";"), []string{}, false
	for _, p := range parts {
		if !done && p == entry {
			done = true
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";"), done
}
