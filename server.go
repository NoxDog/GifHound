// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed ui/index.html
var indexHTML []byte

// Server is the local-only UI backend. A random key in a cookie keeps other
// programs and web pages from talking to it.
type Server struct {
	app *App
	key string
	ln  net.Listener
}

func NewServer(a *App, addr string) (*Server, error) {
	b := make([]byte, 16)
	rand.Read(b)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return &Server{app: a, key: hex.EncodeToString(b), ln: ln}, nil
}

// URL opens the UI and hands the browser its key.
func (s *Server) URL() string { return fmt.Sprintf("http://%s/?k=%s", s.ln.Addr(), s.key) }

func (s *Server) Serve() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.index)
	mux.HandleFunc("/media/", s.auth(s.media))
	mux.HandleFunc("/events", s.auth(s.events))
	mux.HandleFunc("/api/", s.auth(s.api))
	return (&http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}).Serve(s.ln)
}

func (s *Server) ok(r *http.Request) bool {
	c, err := r.Cookie("gh_k")
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.key)) == 1
}

func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.ok(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		if r.Method == "POST" && r.Header.Get("X-GH") != "1" { // blocks cross-site form posts
			http.Error(w, "forbidden", 403)
			return
		}
		h(w, r)
	}
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if k := r.URL.Query().Get("k"); k != "" {
		if subtle.ConstantTimeCompare([]byte(k), []byte(s.key)) != 1 {
			http.Error(w, "forbidden", 403)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "gh_k", Value: s.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if !s.ok(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if dev := os.Getenv("GH_UI"); dev != "" { // live-edit the UI while developing
		http.ServeFile(w, r, dev)
		return
	}
	w.Write(indexHTML)
}

func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimPrefix(r.URL.Path, "/media/"))
	if name == "." || name == "/" || strings.ContainsAny(name, `\/:`) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeFile(w, r, filepath.Join(s.app.Store.lib, name))
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "no streaming", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	c := s.app.subscribe()
	defer s.app.unsubscribe(c)
	fmt.Fprint(w, ": hi\n\n")
	fl.Flush()
	tick := time.NewTicker(25 * time.Second)
	defer tick.Stop()
	for {
		select {
		case b := <-c:
			fmt.Fprintf(w, "data: %s\n\n", b)
			fl.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(v)
}

type req struct {
	ID     int64    `json:"id"`
	IDs    []int64  `json:"ids"`
	Tags   []string `json:"tags"`
	Add    []string `json:"add"`
	Remove []string `json:"remove"`
	Title  *string  `json:"title"`
	Text   string   `json:"text"`
	URLs   []string `json:"urls"`
	URL    string   `json:"url"`
	Mode   string   `json:"mode"`
	AsGif  *bool    `json:"asGif"`
	W      int      `json:"w"`
	H      int      `json:"h"`
	DHash  string   `json:"dhash"`
	Keep   int64    `json:"keep"`
	Drop   int64    `json:"drop"`
	A      int64    `json:"a"`
	B      int64    `json:"b"`
	From   string   `json:"from"`
	To     string   `json:"to"`
	What   string   `json:"what"`
	APIID  string   `json:"apiId"`
	Hash   string   `json:"apiHash"`
	Phone  string   `json:"phone"`
	Code   string   `json:"code"`
	Pass   string   `json:"password"`
	Delete bool     `json:"delete"`
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	a := s.app
	route := strings.TrimPrefix(r.URL.Path, "/api/")
	var in req
	if route == "settings" {
		var st Settings
		if err := readJSON(r, &st); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, nil, a.SaveSettings(st))
		return
	}
	if r.Method == "POST" && r.Header.Get("Content-Type") == "application/json" {
		if err := readJSON(r, &in); err != nil {
			reply(w, nil, err)
			return
		}
	}
	switch route {
	case "state":
		all, _ := a.Store.All()
		failed, _ := a.Store.FailedList()
		reply(w, map[string]any{"settings": a.Settings(), "ffmpeg": a.ffmpegPath() != "", "hotkeyErr": a.HotkeyErr,
			"count": len(all), "failed": len(failed), "version": appVersion, "root": a.Root, "links": a.LinkStats(), "updated": a.JustUpdated}, nil)
		a.JustUpdated = false

	case "gifs":
		all, err := a.Store.All()
		if err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, Search(all, r.URL.Query().Get("q"), r.URL.Query().Get("sort")), nil)

	case "tags":
		tags, err := a.Store.Tags()
		if err != nil {
			reply(w, nil, err)
			return
		}
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n <= 0 {
			n = 12
		}
		if r.URL.Query().Has("prefix") {
			tags = Suggest(tags, r.URL.Query().Get("prefix"), n)
		}
		reply(w, tags, nil)

	case "add": // the link box: any links, one or many
		links := in.URLs
		if in.Text != "" {
			for _, m := range urlRe.FindAllString(in.Text, -1) {
				links = append(links, cleanFoundURL(m))
			}
		}
		if len(links) == 0 {
			reply(w, nil, fmt.Errorf("no links found. Paste a link starting with https://"))
			return
		}
		jobs := []*Job{}
		seen := map[string]bool{}
		for _, l := range links {
			if !seen[l] {
				seen[l] = true
				jobs = append(jobs, a.Fetch.Add(l, "", in.Tags))
			}
		}
		reply(w, jobs, nil)

	case "upload": // a file dropped on the window
		name := r.URL.Query().Get("name")
		tags := slugTags(strings.TrimSuffix(name, filepath.Ext(name)))
		if t := r.URL.Query().Get("tags"); t != "" {
			tags = append(tags, strings.Split(t, ",")...)
		}
		src := "file"
		if r.URL.Query().Get("source") == "telegram" {
			src = "telegram"
		}
		g, dup, err := a.saveStream(io.LimitReader(r.Body, maxDownload+1), Gif{Source: src}, tags)
		if err == nil {
			a.Emit("library", nil)
		}
		reply(w, map[string]any{"gif": g, "dup": dup}, err)

	case "gif":
		g, err := a.Store.Get(in.ID)
		if err != nil {
			reply(w, nil, fmt.Errorf("that GIF is gone"))
			return
		}
		switch in.Mode {
		case "tags":
			err = a.Store.SetTags(g.ID, in.Tags)
		case "edit":
			if len(in.Add) > 0 {
				err = a.Store.AddTags(g.ID, in.Add)
			}
			if err == nil && len(in.Remove) > 0 {
				err = a.Store.RemoveTags(g.ID, in.Remove)
			}
			if err == nil && in.Title != nil {
				err = a.Store.SetTitle(g.ID, *in.Title)
			}
		case "meta":
			err = a.Store.SetMeta(g.ID, in.W, in.H, in.DHash)
			reply(w, nil, err)
			return
		case "delete":
			err = a.Store.Delete(g.ID)
		case "fav":
			err = a.Store.SetFav(g.ID, !g.Fav)
		case "suggest":
			tags, _ := a.Store.Tags()
			reply(w, SuggestFor(g, tags), nil)
			return
		}
		if err == nil {
			a.Emit("library", nil)
		}
		g2, _ := a.Store.Get(in.ID)
		reply(w, g2, err)

	case "bulk":
		var err error
		for _, id := range in.IDs {
			switch {
			case in.Delete:
				err = a.Store.Delete(id)
			default:
				if len(in.Add) > 0 {
					err = a.Store.AddTags(id, in.Add)
				}
				if err == nil && len(in.Remove) > 0 {
					err = a.Store.RemoveTags(id, in.Remove)
				}
			}
			if err != nil {
				break
			}
		}
		a.Emit("library", nil)
		reply(w, nil, err)

	case "send": // copy | paste | drag
		g, err := a.Store.Get(in.ID)
		if err != nil {
			reply(w, nil, fmt.Errorf("that GIF is gone"))
			return
		}
		asGif := a.Settings().SendAsGif
		if in.AsGif != nil {
			asGif = *in.AsGif
		}
		if in.Mode == "link" {
			a.Store.MarkUsed(g.ID)
			reply(w, map[string]string{"link": firstNonEmpty(g.PageURL, g.URL)}, nil)
			return
		}
		p, note, err := a.PrepareSend(g, asGif)
		if err != nil {
			reply(w, nil, err)
			return
		}
		switch in.Mode {
		case "drag":
			err = a.Plat.StartDrag(p)
		case "paste": // the picker: put it on the clipboard and go back where you were
			if err = a.Plat.CopyFiles([]string{p}); err == nil {
				if a.Settings().AutoPaste {
					err = a.Plat.PasteToPrevious()
				} else {
					a.Plat.BackToPrevious()
				}
			}
		default:
			err = a.Plat.CopyFiles([]string{p})
		}
		if err == nil {
			a.Store.MarkUsed(g.ID)
		}
		reply(w, map[string]string{"note": note}, err)

	case "picker/close":
		a.Plat.BackToPrevious()
		reply(w, nil, nil)

	case "failed":
		f, err := a.Store.FailedList()
		reply(w, f, err)

	case "failed/retry":
		f, _ := a.Store.FailedList()
		n := 0
		for _, x := range f {
			if in.URL == "" || x.URL == in.URL {
				a.Fetch.Add(x.URL, x.Source, nil)
				n++
			}
		}
		reply(w, map[string]int{"queued": n}, nil)

	case "failed/clear":
		a.Store.ClearFailed(in.URL)
		reply(w, nil, nil)

	case "import/scan": // a Discord data package zip, or any text/json file
		s.importScan(w, r)

	case "import/queue":
		for _, u := range in.URLs {
			a.Fetch.Add(u, "discord", in.Tags)
		}
		reply(w, map[string]int{"queued": len(in.URLs)}, nil)

	case "dupes":
		d, err := a.Store.Dupes(8)
		reply(w, d, err)

	case "merge":
		err := a.Store.Merge(in.Keep, in.Drop)
		a.Emit("library", nil)
		reply(w, nil, err)

	case "notdupe":
		a.Store.NotDupe(in.A, in.B)
		reply(w, nil, nil)

	case "tag/rename":
		err := a.Store.RenameTag(in.From, in.To)
		a.Emit("library", nil)
		reply(w, nil, err)

	case "ffmpeg/install":
		go func() {
			last := time.Time{}
			err := a.InstallFfmpeg(func(done, total int64) {
				if time.Since(last) > 300*time.Millisecond {
					last = time.Now()
					a.Emit("ffmpeg", map[string]int64{"done": done, "total": total})
				}
			})
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			a.Emit("ffmpeg", map[string]any{"finished": true, "error": msg, "ok": a.ffmpegPath() != ""})
		}()
		reply(w, nil, nil)

	case "update/check":
		info, err := a.CheckUpdate()
		reply(w, info, err)

	case "update/install":
		if !a.updating.CompareAndSwap(false, true) {
			reply(w, nil, fmt.Errorf("an update is already downloading"))
			return
		}
		go func() {
			defer a.updating.Store(false)
			last := time.Time{}
			path, info, err := a.DownloadUpdate(func(done, total int64) {
				if time.Since(last) > 250*time.Millisecond {
					last = time.Now()
					a.Emit("update", map[string]int64{"done": done, "total": total})
				}
			})
			if err == nil {
				a.Emit("update", map[string]any{"restarting": true, "latest": info.Latest})
				err = a.Plat.ApplyUpdate(path)
			}
			if err != nil {
				a.Emit("update", map[string]any{"finished": true, "error": err.Error()})
			}
		}()
		reply(w, nil, nil)

	case "tg/status":
		reply(w, a.TG.Status(), nil)
	case "tg/start":
		reply(w, a.TG.Status(), a.TG.Start(in.APIID, in.Hash, in.Phone))
	case "tg/code":
		a.TG.Code(in.Code)
		reply(w, nil, nil)
	case "tg/password":
		a.TG.Password(in.Pass)
		reply(w, nil, nil)
	case "tg/cancel":
		a.TG.Cancel()
		reply(w, nil, nil)
	case "tg/logout":
		reply(w, nil, a.TG.Logout())

	case "links/check":
		if a.Settings().NoLinkCheck {
			reply(w, nil, fmt.Errorf("the dead-link checker is turned off in Settings"))
			return
		}
		reply(w, map[string]bool{"started": a.CheckLinks()}, nil)

	case "backup":
		go func() {
			last := time.Time{}
			p, err := a.Backup(func(done, total int) {
				if time.Since(last) > 200*time.Millisecond {
					last = time.Now()
					a.Emit("backup", map[string]int{"done": done, "total": total})
				}
			})
			msg := ""
			if err != nil {
				msg = err.Error()
			}
			a.Emit("backup", map[string]any{"finished": true, "path": p, "error": msg})
		}()
		reply(w, nil, nil)

	case "open": // web links in the guides
		if !strings.HasPrefix(in.URL, "https://") {
			reply(w, nil, fmt.Errorf("only web links"))
			return
		}
		a.Plat.OpenURL(in.URL)
		reply(w, nil, nil)

	case "reveal":
		p := a.Root
		if in.ID != 0 {
			if g, err := a.Store.Get(in.ID); err == nil {
				p = a.Store.Path(g)
			}
		} else if in.What == "library" {
			p = a.Store.lib
		} else if in.What == "backups" {
			p = filepath.Join(a.Root, "backups")
		} else if in.What != "" && strings.HasPrefix(filepath.Clean(in.What), filepath.Join(a.Root, "backups")) {
			p = in.What
		}
		a.Plat.Reveal(p)
		reply(w, nil, nil)

	default:
		http.NotFound(w, r)
	}
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func (s *Server) importScan(w http.ResponseWriter, r *http.Request) {
	a := s.app
	name := r.URL.Query().Get("name")
	tmp, err := os.CreateTemp(a.TmpDir, "import-*")
	if err != nil {
		reply(w, nil, err)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, err := io.Copy(tmp, io.LimitReader(r.Body, 4<<30))
	if err != nil {
		reply(w, nil, err)
		return
	}
	have := func(u string) bool { return a.Store.ByURL(u) != 0 }
	var found []*Found
	if strings.HasSuffix(strings.ToLower(name), ".zip") {
		found, err = ScanZip(tmp, n, have)
		if err != nil {
			reply(w, nil, fmt.Errorf("couldn't open that zip: %v", err))
			return
		}
	} else {
		tmp.Seek(0, 0)
		b, _ := io.ReadAll(io.LimitReader(tmp, 512<<20))
		found = ScanText(name, b, have)
	}
	reply(w, found, nil)
}
