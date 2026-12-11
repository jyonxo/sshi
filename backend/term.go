package main

import (
	"encoding/base64"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Terminal output is kept in a bounded buffer addressed by absolute byte offset so the browser can
// long-poll with ?from=<offset>. This works through any HTTP gateway (no WebSocket needed) and
// lets a flaky connection resume without losing output.
const termBuf = 1 << 20

type term struct {
	sess  *ssh.Session
	stdin io.WriteCloser

	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	base   int64 // absolute offset of buf[0]
	closed bool
}

func newTerm(c *ssh.Client, cols, rows int) (*term, error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, err
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		sess.Close()
		return nil, err
	}
	in, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	sess.Stderr = nil // pty merges stderr into stdout
	t := &term{sess: sess, stdin: in}
	t.cond = sync.NewCond(&t.mu)
	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}
	go func() {
		b := make([]byte, 32<<10)
		for {
			n, err := out.Read(b)
			if n > 0 {
				t.mu.Lock()
				t.buf = append(t.buf, b[:n]...)
				if over := len(t.buf) - termBuf; over > 0 {
					t.buf = append([]byte(nil), t.buf[over:]...)
					t.base += int64(over)
				}
				t.cond.Broadcast()
				t.mu.Unlock()
			}
			if err != nil {
				break
			}
		}
		_ = sess.Wait()
		t.mu.Lock()
		t.closed = true
		t.cond.Broadcast()
		t.mu.Unlock()
	}()
	return t, nil
}

func (t *term) close() { t.sess.Close() }

// read blocks up to wait for data past `from`.
func (t *term) read(from int64, wait time.Duration) (data []byte, next int64, closed bool) {
	deadline := time.AfterFunc(wait, func() { t.mu.Lock(); t.cond.Broadcast(); t.mu.Unlock() })
	defer deadline.Stop()
	end := time.Now().Add(wait)
	t.mu.Lock()
	defer t.mu.Unlock()
	for from >= t.base+int64(len(t.buf)) && !t.closed && time.Now().Before(end) {
		t.cond.Wait()
	}
	if from < t.base {
		from = t.base
	}
	off := int(from - t.base)
	if off > len(t.buf) {
		off = len(t.buf)
	}
	data = append([]byte(nil), t.buf[off:]...)
	return data, t.base + int64(len(t.buf)), t.closed && off >= len(t.buf)
}

func dim(r *http.Request, k string, def int) int {
	if n, err := strconv.Atoi(r.URL.Query().Get(k)); err == nil && n > 0 && n < 1000 {
		return n
	}
	return def
}

func (ss *session) term(r *http.Request) *term {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.terms[r.URL.Query().Get("id")]
}

func (s *Server) handleTermOpen(w http.ResponseWriter, r *http.Request, ss *session) {
	t, err := newTerm(ss.client, dim(r, "cols", 80), dim(r, "rows", 24))
	if err != nil {
		fail(w, 502, err)
		return
	}
	id := randID()
	ss.mu.Lock()
	ss.terms[id] = t
	ss.mu.Unlock()
	writeJSON(w, 200, map[string]string{"id": id})
}

func (s *Server) handleTermRead(w http.ResponseWriter, r *http.Request, ss *session) {
	t := ss.term(r)
	if t == nil {
		fail(w, 404, "no such terminal")
		return
	}
	from, _ := strconv.ParseInt(r.URL.Query().Get("from"), 10, 64)
	data, next, closed := t.read(from, 20*time.Second)
	writeJSON(w, 200, map[string]any{"data": base64.StdEncoding.EncodeToString(data), "next": next, "closed": closed})
}

func (s *Server) handleTermWrite(w http.ResponseWriter, r *http.Request, ss *session) {
	t := ss.term(r)
	if t == nil {
		fail(w, 404, "no such terminal")
		return
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if _, err := t.stdin.Write(b); err != nil {
		fail(w, 502, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleTermResize(w http.ResponseWriter, r *http.Request, ss *session) {
	t := ss.term(r)
	if t == nil {
		fail(w, 404, "no such terminal")
		return
	}
	_ = t.sess.WindowChange(dim(r, "rows", 24), dim(r, "cols", 80))
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleTermClose(w http.ResponseWriter, r *http.Request, ss *session) {
	if t := ss.term(r); t != nil {
		t.close()
		ss.mu.Lock()
		delete(ss.terms, r.URL.Query().Get("id"))
		ss.mu.Unlock()
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
