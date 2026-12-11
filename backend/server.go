package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type Config struct {
	HostKeyFile string
	DevNoAuth   bool   // skip the UGOS-gateway admin check (dev/tests)
	Standalone  bool   // run outside UGOS: serve the UI ourselves, no gateway headers
	WWW         string // static UI directory (standalone mode)
	TargetHost  string // the one SSH host this instance may connect to (default 127.0.0.1)
}

func (c Config) target() string {
	if c.TargetHost == "" {
		return "127.0.0.1"
	}
	return c.TargetHost
}

type session struct {
	owner  string // Ugreen-User-ID that created it
	label  string
	client *ssh.Client
	sftp   *sftp.Client
	mu     sync.Mutex
	terms  map[string]*term
}

type Server struct {
	cfg      Config
	mu       sync.Mutex
	sessions map[string]*session
	hkMu     sync.Mutex
}

func NewServer(cfg Config) *Server { return &Server{cfg: cfg, sessions: map[string]*session{}} }

func (s *Server) CloseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, ss := range s.sessions {
		ss.close()
		delete(s.sessions, id)
	}
}

func (ss *session) close() {
	ss.mu.Lock()
	for _, t := range ss.terms {
		t.close()
	}
	ss.mu.Unlock()
	ss.sftp.Close()
	ss.client.Close()
}

func randID() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, code int, err any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprint(err)})
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/connect", s.handleConnect)
	mux.HandleFunc("/whoami", s.handleWhoami)
	mux.HandleFunc("/disconnect", s.withSession(s.handleDisconnect))
	mux.HandleFunc("/term/open", s.withSession(s.handleTermOpen))
	mux.HandleFunc("/term/read", s.withSession(s.handleTermRead))
	mux.HandleFunc("/term/write", s.withSession(s.handleTermWrite))
	mux.HandleFunc("/term/resize", s.withSession(s.handleTermResize))
	mux.HandleFunc("/term/close", s.withSession(s.handleTermClose))
	mux.HandleFunc("/fs/list", s.withSession(s.handleList))
	mux.HandleFunc("/fs/download", s.withSession(s.handleDownload))
	mux.HandleFunc("/fs/upload", s.withSession(s.handleUpload))
	mux.HandleFunc("/fs/mkdir", s.withSession(s.handleMkdir))
	mux.HandleFunc("/fs/rename", s.withSession(s.handleRename))
	mux.HandleFunc("/fs/delete", s.withSession(s.handleDelete))

	var static http.Handler
	if s.cfg.Standalone && s.cfg.WWW != "" {
		static = http.FileServer(http.Dir(s.cfg.WWW))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if static != nil && !strings.HasPrefix(r.URL.Path, "/api/") {
			static.ServeHTTP(w, r)
			return
		}
		// CSRF / cross-site protection: browsers send Origin on cross-origin requests.
		if o := r.Header.Get("Origin"); o != "" {
			if u, err := url.Parse(o); err != nil || u.Host != r.Host {
				fail(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		// The gateway forwards /api/...; accept it with or without the prefix.
		r.URL.Path = "/" + strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api"), "/")
		if !s.cfg.DevNoAuth && !s.cfg.Standalone && r.Header.Get("Ugreen-User-Type") != "admin" {
			fail(w, http.StatusForbidden, "administrator access required")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) handleWhoami(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]string{"user": r.Header.Get("Ugreen-User-Name")})
}

// ---- host key pinning (trust on first use; loopback only) ----

func (s *Server) hostKeyCallback(addr string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		s.hkMu.Lock()
		defer s.hkMu.Unlock()
		sum := sha256.Sum256(key.Marshal())
		fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
		known := map[string]string{}
		if b, err := os.ReadFile(s.cfg.HostKeyFile); err == nil {
			_ = json.Unmarshal(b, &known)
		}
		if old, ok := known[addr]; ok {
			if old != fp {
				return fmt.Errorf("SSH host key for %s changed (expected %s, got %s); refusing to connect", addr, old, fp)
			}
			return nil
		}
		known[addr] = fp
		b, _ := json.MarshalIndent(known, "", "  ")
		return os.WriteFile(s.cfg.HostKeyFile, b, 0o600)
	}
}

// ---- connect ----

type connectReq struct {
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	PrivateKey string `json:"privateKey"`
	Passphrase string `json:"passphrase"`
}

func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		fail(w, 405, "POST only")
		return
	}
	var req connectReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.Username == "" {
		fail(w, 400, "username required")
		return
	}
	if req.Port == 0 {
		req.Port = 22
	}
	var auth []ssh.AuthMethod
	if req.PrivateKey != "" {
		var signer ssh.Signer
		var err error
		if req.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(req.PrivateKey), []byte(req.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(req.PrivateKey))
		}
		if err != nil {
			fail(w, 400, "bad private key: "+err.Error())
			return
		}
		auth = append(auth, ssh.PublicKeys(signer))
	}
	if req.Password != "" {
		auth = append(auth, ssh.Password(req.Password), ssh.KeyboardInteractive(
			func(_, _ string, qs []string, _ []bool) ([]string, error) {
				a := make([]string, len(qs))
				for i := range a {
					a[i] = req.Password
				}
				return a, nil
			}))
	}
	if len(auth) == 0 {
		fail(w, 400, "password or private key required")
		return
	}
	// The target is fixed by the operator (default: the NAS itself); users cannot choose it, so this
	// is not a general SSH proxy.
	addr := net.JoinHostPort(s.cfg.target(), fmt.Sprint(req.Port))
	client, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User: req.Username, Auth: auth,
		HostKeyCallback: s.hostKeyCallback(addr),
		Timeout:         15 * time.Second,
	})
	if err != nil {
		code := 502
		if strings.Contains(err.Error(), "unable to authenticate") {
			code = 401
		} else if strings.Contains(err.Error(), "host key") {
			code = 409
		}
		fail(w, code, err)
		return
	}
	sc, err := sftp.NewClient(client)
	if err != nil {
		client.Close()
		fail(w, 502, "SFTP unavailable: "+err.Error())
		return
	}
	id := randID()
	ss := &session{owner: r.Header.Get("Ugreen-User-ID"), label: req.Username + "@" + s.cfg.target(), client: client, sftp: sc, terms: map[string]*term{}}
	s.mu.Lock()
	s.sessions[id] = ss
	s.mu.Unlock()
	go func() { // drop the session if the SSH connection dies
		_ = client.Wait()
		s.mu.Lock()
		delete(s.sessions, id)
		s.mu.Unlock()
		ss.close()
	}()
	writeJSON(w, 200, map[string]string{"session": id, "label": ss.label})
}

// withSession looks up ?s=<token> and checks the session belongs to the calling UGOS user.
func (s *Server) withSession(h func(http.ResponseWriter, *http.Request, *session)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		ss := s.sessions[r.URL.Query().Get("s")]
		s.mu.Unlock()
		if ss == nil || ss.owner != r.Header.Get("Ugreen-User-ID") {
			fail(w, 401, "not connected")
			return
		}
		h(w, r, ss)
	}
}

func (s *Server) handleDisconnect(w http.ResponseWriter, r *http.Request, ss *session) {
	s.mu.Lock()
	delete(s.sessions, r.URL.Query().Get("s"))
	s.mu.Unlock()
	ss.close()
	writeJSON(w, 200, map[string]bool{"ok": true})
}
