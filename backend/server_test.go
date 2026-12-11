package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// fakeSSHD is a minimal sshd: password auth admin/secret, an echo-ish shell, and the sftp subsystem.
func fakeSSHD(t *testing.T) (port int) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	_ = pub
	signer, _ := ssh.NewSignerFromKey(priv)
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if c.User() == "admin" && string(p) == "secret" {
			return nil, nil
		}
		return nil, fmt.Errorf("denied")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, creqs, _ := nc.Accept()
					go func() {
						for r := range creqs {
							switch r.Type {
							case "pty-req", "window-change":
								r.Reply(true, nil)
							case "shell":
								r.Reply(true, nil)
								go func() {
									ch.Write([]byte("NAS$ "))
									buf := make([]byte, 256)
									for {
										n, err := ch.Read(buf)
										if err != nil {
											return
										}
										fmt.Fprintf(ch, "got:%s\nNAS$ ", strings.TrimSpace(string(buf[:n])))
									}
								}()
							case "subsystem":
								r.Reply(true, nil)
								srv, _ := sftp.NewServer(ch)
								srv.Serve()
								ch.Close()
							default:
								r.Reply(false, nil)
							}
						}
					}()
				}
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port
}

type api struct {
	t    *testing.T
	base string
	hdr  http.Header
}

func (a *api) do(method, p string, body io.Reader, hdr http.Header) (*http.Response, []byte) {
	req, _ := http.NewRequest(method, a.base+p, body)
	for k, v := range a.hdr {
		req.Header[k] = v
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}
func (a *api) json(method, p string, v any) (int, map[string]any) {
	b, _ := json.Marshal(v)
	resp, out := a.do(method, p, bytes.NewReader(b), nil)
	m := map[string]any{}
	_ = json.Unmarshal(out, &m)
	return resp.StatusCode, m
}

func TestEndToEnd(t *testing.T) {
	port := fakeSSHD(t)
	dir := t.TempDir()
	s := NewServer(Config{HostKeyFile: filepath.Join(dir, "hk.json")})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	admin := http.Header{"Ugreen-User-Type": {"admin"}, "Ugreen-User-Id": {"1"}}
	a := &api{t: t, base: ts.URL + "/api", hdr: admin}

	// non-admins are rejected before anything else
	if resp, _ := (&api{t: t, base: ts.URL + "/api", hdr: http.Header{"Ugreen-User-Type": {"users"}}}).do("GET", "/whoami", nil, nil); resp.StatusCode != 403 {
		t.Fatalf("non-admin got %d", resp.StatusCode)
	}
	if code, _ := a.json("POST", "/connect", map[string]any{"port": port, "username": "admin", "password": "wrong"}); code != 401 {
		t.Fatalf("bad password => %d", code)
	}
	code, m := a.json("POST", "/connect", map[string]any{"port": port, "username": "admin", "password": "secret"})
	if code != 200 {
		t.Fatalf("connect => %d %v", code, m)
	}
	sid := m["session"].(string)
	q := "?s=" + sid

	// another UGOS user cannot hijack the session
	other := &api{t: t, base: ts.URL + "/api", hdr: http.Header{"Ugreen-User-Type": {"admin"}, "Ugreen-User-Id": {"2"}}}
	if resp, _ := other.do("GET", "/fs/list"+q, nil, nil); resp.StatusCode != 401 {
		t.Fatalf("session hijack => %d", resp.StatusCode)
	}

	// files: upload 3MB, list, download, rename, delete
	base := filepath.Join(dir, "remote")
	if code, m := a.json("POST", "/fs/mkdir"+q, map[string]string{"path": base}); code != 200 {
		t.Fatal(code, m)
	}
	payload := bytes.Repeat([]byte("abc"), 1_000_000)
	if resp, b := a.do("PUT", "/fs/upload"+q+"&path="+base+"/big.bin", bytes.NewReader(payload), nil); resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, string(b))
	}
	if got, _ := os.ReadFile(base + "/big.bin"); !bytes.Equal(got, payload) {
		t.Fatal("upload content mismatch")
	}
	// overwrite works and leaves no .part files
	a.do("PUT", "/fs/upload"+q+"&path="+base+"/big.bin", strings.NewReader("small"), nil)
	if got, _ := os.ReadFile(base + "/big.bin"); string(got) != "small" {
		t.Fatalf("overwrite failed: %q", got)
	}
	_, lb := a.do("GET", "/fs/list"+q+"&path="+base, nil, nil)
	if !strings.Contains(string(lb), `"big.bin"`) || strings.Contains(string(lb), ".part-") {
		t.Fatalf("list: %s", lb)
	}
	if _, dl := a.do("GET", "/fs/download"+q+"&path="+base+"/big.bin", nil, nil); string(dl) != "small" {
		t.Fatalf("download: %q", dl)
	}
	if code, m := a.json("POST", "/fs/rename"+q, map[string]string{"from": base + "/big.bin", "to": base + "/r.bin"}); code != 200 {
		t.Fatal(code, m)
	}
	if code, _ := a.json("POST", "/fs/delete"+q, map[string]string{"path": "/"}); code != 400 {
		t.Fatalf("delete / => %d", code)
	}
	if code, _ := a.json("POST", "/fs/delete"+q, map[string]string{"path": base}); code != 200 {
		t.Fatal("delete failed")
	}
	if _, err := os.Stat(base); err == nil {
		t.Fatal("dir still exists")
	}

	// terminal: open, write, long-poll read
	_, m = a.json("POST", "/term/open"+q+"&cols=100&rows=30", nil)
	tid := m["id"].(string)
	tq := q + "&id=" + tid
	var out string
	var next float64
	read := func(until string) {
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(out, until) && time.Now().Before(deadline) {
			_, rm := a.json("GET", fmt.Sprintf("/term/read%s&from=%d", tq, int64(next)), nil)
			d, _ := base64.StdEncoding.DecodeString(rm["data"].(string))
			out += string(d)
			next = rm["next"].(float64)
		}
	}
	read("NAS$ ")
	a.do("POST", "/term/write"+tq, strings.NewReader("hello"), nil)
	read("got:hello")
	if !strings.Contains(out, "got:hello") {
		t.Fatalf("terminal output: %q", out)
	}
	if code, _ := a.json("POST", "/term/resize"+tq+"&cols=120&rows=40", nil); code != 200 {
		t.Fatal("resize")
	}
	// Resume from an old offset returns the retained history, not an error.
	_, rm := a.json("GET", "/term/read"+tq+"&from=0", nil)
	if rm["data"] == "" {
		t.Fatal("no history on resume")
	}

	// host key pinning: a different server on the same address must be refused
	a.json("POST", "/disconnect"+q, nil)
	b, _ := os.ReadFile(s.cfg.HostKeyFile)
	var known map[string]string
	_ = json.Unmarshal(b, &known)
	for k := range known {
		known[k] = "SHA256:tampered"
	}
	b, _ = json.Marshal(known)
	_ = os.WriteFile(s.cfg.HostKeyFile, b, 0o600)
	if code, _ := a.json("POST", "/connect", map[string]any{"port": port, "username": "admin", "password": "secret"}); code != 409 {
		t.Fatalf("host key change => %d", code)
	}
}

func TestStandalone(t *testing.T) {
	port := fakeSSHD(t)
	www := t.TempDir()
	os.WriteFile(filepath.Join(www, "index.html"), []byte("<h1>ui</h1>"), 0o644)
	s := NewServer(Config{HostKeyFile: filepath.Join(t.TempDir(), "hk.json"), Standalone: true, WWW: www, TargetHost: "127.0.0.1"})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	a := &api{t: t, base: ts.URL}
	if _, b := a.do("GET", "/", nil, nil); !strings.Contains(string(b), "<h1>ui</h1>") {
		t.Fatalf("static: %s", b)
	}
	// no gateway headers needed in standalone mode
	code, m := (&api{t: t, base: ts.URL + "/api"}).json("POST", "/connect", map[string]any{"port": port, "username": "admin", "password": "secret"})
	if code != 200 {
		t.Fatalf("connect %d %v", code, m)
	}
	// cross-site requests are refused
	resp, _ := a.do("POST", "/api/connect", strings.NewReader("{}"), http.Header{"Origin": {"http://evil.example"}})
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin => %d", resp.StatusCode)
	}
}
