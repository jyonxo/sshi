package main

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/pkg/sftp"
)

type entry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Link  bool   `json:"link"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	Mode  uint32 `json:"mode"`
}

func qpath(r *http.Request) string { return r.URL.Query().Get("path") }

func (s *Server) handleList(w http.ResponseWriter, r *http.Request, ss *session) {
	p := qpath(r)
	if p == "" || p == "." {
		p, _ = ss.sftp.Getwd()
	}
	real, err := ss.sftp.RealPath(p)
	if err != nil {
		fail(w, 404, err)
		return
	}
	infos, err := ss.sftp.ReadDir(real)
	if err != nil {
		fail(w, 403, err)
		return
	}
	out := make([]entry, 0, len(infos))
	for _, fi := range infos {
		out = append(out, entry{fi.Name(), fi.IsDir(), fi.Mode()&os.ModeSymlink != 0, fi.Size(), fi.ModTime().Unix(), uint32(fi.Mode().Perm())})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	writeJSON(w, 200, map[string]any{"path": real, "entries": out})
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request, ss *session) {
	p := qpath(r)
	f, err := ss.sftp.Open(p)
	if err != nil {
		fail(w, 404, err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		fail(w, 400, "not a regular file")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprint(st.Size()))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(p)}))
	_, _ = io.Copy(w, f) // streamed; never held in memory
}

// Upload streams the raw request body straight to the NAS, via a temp name so an interrupted
// transfer never leaves a truncated file under the final name.
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request, ss *session) {
	p := qpath(r)
	tmp := p + ".part-" + randID()[:8]
	f, err := ss.sftp.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		fail(w, 403, err)
		return
	}
	_, err = io.Copy(f, r.Body)
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err == nil {
		_ = ss.sftp.Remove(p) // SFTP rename won't overwrite
		err = ss.sftp.Rename(tmp, p)
	}
	if err != nil {
		_ = ss.sftp.Remove(tmp)
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func body(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request, ss *session) {
	var b struct{ Path string }
	if body(r, &b) != nil || b.Path == "" {
		fail(w, 400, "path required")
		return
	}
	if err := ss.sftp.Mkdir(b.Path); err != nil {
		fail(w, 403, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request, ss *session) {
	var b struct{ From, To string }
	if body(r, &b) != nil || b.From == "" || b.To == "" {
		fail(w, 400, "from and to required")
		return
	}
	if _, err := ss.sftp.Lstat(b.To); err == nil {
		fail(w, 409, "destination already exists")
		return
	}
	if err := ss.sftp.Rename(b.From, b.To); err != nil {
		fail(w, 403, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request, ss *session) {
	var b struct{ Path string }
	if body(r, &b) != nil {
		fail(w, 400, "path required")
		return
	}
	clean := path.Clean("/" + strings.TrimSpace(b.Path))
	if b.Path == "" || clean == "/" || strings.HasSuffix(b.Path, "/..") || b.Path == ".." {
		fail(w, 400, "refusing to delete this path")
		return
	}
	if err := removeAll(ss.sftp, b.Path); err != nil {
		fail(w, 403, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// removeAll deletes recursively without following symlinks.
func removeAll(c *sftp.Client, p string) error {
	st, err := c.Lstat(p)
	if err != nil {
		return err
	}
	if st.IsDir() {
		infos, err := c.ReadDir(p)
		if err != nil {
			return err
		}
		for _, fi := range infos {
			if err := removeAll(c, path.Join(p, fi.Name())); err != nil {
				return err
			}
		}
		return c.RemoveDirectory(p)
	}
	return c.Remove(p)
}
