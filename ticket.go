//go:build windows

package main

import (
	"crypto/rand"
	"fmt"
	"log"
	"runtime/debug"
	"sync"
)

// Địa chỉ mở cửa sổ nằm trên dòng lệnh nên tiến trình khác đọc được. Vì vậy nó
// chỉ mang một "vé" dùng một lần; trang web đổi vé lấy token thật qua /api/hello.
type ticketBox struct {
	sync.Mutex
	open  map[string]bool // true = đã dùng
	token string
	fixed string // chỉ dùng với -serve khi phát triển
}

var tickets = ticketBox{open: map[string]bool{}}

func (b *ticketBox) issue() string {
	b.Lock()
	defer b.Unlock()
	t := rand.Text()
	for k, used := range b.open {
		if !used {
			delete(b.open, k) // vé cũ chưa dùng thì hết hiệu lực
		}
	}
	b.open[t] = false
	return t
}

func (b *ticketBox) used(t string) bool {
	b.Lock()
	defer b.Unlock()
	return b.open[t]
}

func (b *ticketBox) redeem(t string) (string, bool) {
	b.Lock()
	defer b.Unlock()
	if b.fixed != "" && t == b.fixed {
		return b.token, true
	}
	if used, ok := b.open[t]; !ok || used {
		return "", false
	}
	b.open[t] = true
	return b.token, true
}

var logged sync.Map

// logOnce ghi mỗi thông điệp một lần, dùng cho việc lặp lại mỗi giây.
func logOnce(format string, a ...any) {
	m := fmt.Sprintf(format, a...)
	if _, dup := logged.LoadOrStore(m, true); !dup {
		log.Print(m)
	}
}

// guard giữ cho lỗi trong một goroutine nền không làm sập cả chương trình.
func guard(what string) {
	if r := recover(); r != nil {
		log.Printf("lỗi trong %s: %v\n%s", what, r, debug.Stack())
	}
}
