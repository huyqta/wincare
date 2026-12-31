//go:build windows && !fakewindow

package main

import (
	"log"
	"os"

	"github.com/jchv/go-webview2"
)

// showWindow chạy trong tiến trình cửa sổ. Mã thoát khác 0 báo cho phần lõi
// biết để chuyển sang cách hiển thị khác.
func showWindow(url, data string) {
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true, DataPath: data,
		WindowOptions: webview2.WindowOptions{Title: "WinCare " + version, Width: 1240, Height: 820, IconId: 1, Center: true},
	})
	if w == nil {
		log.Print("WebView2 không khởi tạo được")
		os.Exit(3)
	}
	w.SetSize(480, 480, webview2.HintMin)
	w.Navigate(url)
	w.Run()
	os.Exit(0)
}
