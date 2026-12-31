//go:build windows && fakewindow

package main

import (
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// Cửa sổ giả để thử phần giám sát: WINCARE_FAKE = ok | crash | hang | late.
func showWindow(url, _ string) {
	host, ticket, _ := strings.Cut(strings.TrimPrefix(url, "http://"), "/#")
	hello := func() {
		r, err := http.Post("http://"+host+"/api/hello", "application/json", strings.NewReader(`{"ticket":"`+ticket+`"}`))
		log.Print("giả: ", r != nil && r.StatusCode == 200, err)
	}
	switch os.Getenv("WINCARE_FAKE") {
	case "crash":
		var p *int
		*p = 1
	case "hang":
		select {}
	case "late":
		hello()
		panic("sập sau khi đã hiện")
	}
	hello()
	time.Sleep(2 * time.Second)
	os.Exit(0)
}
