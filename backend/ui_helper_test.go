package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestServeForUI runs the backend (auth bypassed) against the fake sshd so the frontend can be
// exercised in a browser: NASSSH_UI=1 go test -run ServeForUI -timeout 10m ./backend
func TestServeForUI(t *testing.T) {
	if os.Getenv("NASSSH_UI") != "1" {
		t.Skip("manual UI harness")
	}
	port := fakeSSHD(t)
	dir := t.TempDir()
	s := NewServer(Config{HostKeyFile: filepath.Join(dir, "hk.json"), DevNoAuth: true})
	go http.ListenAndServe("127.0.0.1:21010", s.Handler())
	fmt.Printf("READY sshd=%d dir=%s\n", port, dir)
	time.Sleep(10 * time.Minute)
}
