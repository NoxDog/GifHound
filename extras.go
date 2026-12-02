// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"archive/zip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---- suggested tags ----

// SuggestFor offers tags taken from a gif's title, link and file name, plus
// existing library tags that show up in them.
func SuggestFor(g *Gif, lib []TagCount) []string {
	have := map[string]bool{}
	for _, t := range g.Tags {
		have[t] = true
	}
	var src []string
	add := func(s string) { src = append(src, slugTags(s)...) }
	add(g.Title)
	for _, u := range []string{g.PageURL, g.URL} {
		if u == "" {
			continue
		}
		p := u
		if i := strings.Index(p, "://"); i >= 0 {
			p = p[i+3:]
		}
		if i := strings.IndexAny(p, "/"); i >= 0 {
			p = p[i:]
		} else {
			p = ""
		}
		if i := strings.IndexAny(p, "?#"); i >= 0 {
			p = p[:i]
		}
		for _, seg := range strings.Split(p, "/") {
			seg = strings.TrimSuffix(seg, path.Ext(seg))
			if seg == "view" || seg == "gifs" || seg == "media" || seg == "attachments" || seg == "stickers" {
				continue
			}
			add(seg)
		}
	}
	words := map[string]bool{}
	out := []string{}
	for _, w := range src {
		if w = NormTag(w); w != "" && !have[w] && !words[w] && len(w) <= 30 {
			words[w] = true
			out = append(out, w)
		}
	}
	// library tags (including multi-word ones) found in those words
	joined := " " + strings.Join(src, " ") + " "
	for _, t := range lib {
		if !have[t.Tag] && !words[t.Tag] && strings.Contains(joined, " "+t.Tag+" ") {
			words[t.Tag] = true
			out = append([]string{t.Tag}, out...)
		}
	}
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// ---- dead-link checker ----

type LinkCheck struct {
	running atomic.Bool
}

// LinkStats is what the checker has learned so far.
type LinkStats struct {
	Checked int   `json:"checked"`
	Dead    int   `json:"dead"`
	OK      int   `json:"ok"`
	Linked  int   `json:"linked"` // gifs that came from a link at all
	Last    int64 `json:"last"`
	Running bool  `json:"running"`
}

func (a *App) LinkStats() LinkStats {
	all, _ := a.Store.All()
	st := LinkStats{Running: a.links.running.Load()}
	for _, g := range all {
		if linkOf(g) == "" {
			continue
		}
		st.Linked++
		switch g.Link {
		case "dead":
			st.Dead++
			st.Checked++
		case "ok":
			st.OK++
			st.Checked++
		}
		if g.Checked > st.Last {
			st.Last = g.Checked
		}
	}
	return st
}

// linkOf is the link someone would have shared: the page if there was one.
func linkOf(g *Gif) string {
	if g.PageURL != "" {
		return g.PageURL
	}
	return g.URL
}

// checkLink: state "ok" or "dead"; "" means we couldn't tell (offline, timeout).
func checkLink(u string) (string, string) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return "dead", "not a valid link"
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Range", "bytes=0-2047")
	c := &http.Client{Timeout: 25 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		if strings.Contains(err.Error(), "no such host") {
			return "dead", "the site is gone"
		}
		return "", ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == 404 || resp.StatusCode == 410:
		return "dead", fmt.Sprintf("deleted (%d)", resp.StatusCode)
	case (resp.StatusCode == 401 || resp.StatusCode == 403) && strings.Contains(u, "discord"):
		return "dead", "Discord link expired"
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return "dead", fmt.Sprintf("blocked (%d)", resp.StatusCode)
	case resp.StatusCode == 429 || resp.StatusCode >= 500:
		return "", ""
	case resp.StatusCode >= 400:
		return "dead", resp.Status
	}
	if strings.Contains(u, "discordapp.") && strings.Contains(string(body), "This content is no longer available") {
		return "dead", "Discord link expired"
	}
	return "ok", ""
}

// CheckLinks tests every saved gif's original link, a few at a time.
func (a *App) CheckLinks() bool {
	if a.Settings().NoLinkCheck {
		return false
	}
	if !a.links.running.CompareAndSwap(false, true) {
		return false
	}
	go func() {
		defer a.links.running.Store(false)
		all, _ := a.Store.All()
		var todo []*Gif
		for _, g := range all {
			if linkOf(g) != "" {
				todo = append(todo, g)
			}
		}
		var done, dead atomic.Int64
		total := int64(len(todo))
		jobs := make(chan *Gif)
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for g := range jobs {
					if a.Settings().NoLinkCheck { // switched off mid-run: let the rest drain
						done.Add(1)
						continue
					}
					state, note := checkLink(linkOf(g))
					if state != "" {
						a.Store.SetLink(g.ID, state, note)
					}
					if state == "dead" {
						dead.Add(1)
					}
					a.Emit("links", map[string]int64{"done": done.Add(1), "total": total, "dead": dead.Load()})
				}
			}()
		}
		for _, g := range todo {
			jobs <- g
		}
		close(jobs)
		wg.Wait()
		a.Emit("links", map[string]any{"finished": true, "stats": a.LinkStats()})
		a.Emit("library", nil)
	}()
	return true
}

// AutoCheckLinks runs the checker in the background once a week.
func (a *App) AutoCheckLinks() {
	time.Sleep(20 * time.Second)
	if a.Settings().NoLinkCheck {
		return
	}
	if st := a.LinkStats(); st.Linked > 0 && time.Since(time.Unix(st.Last, 0)) > 7*24*time.Hour {
		a.CheckLinks()
	}
}

// ---- one-click backup ----

// Backup zips the library, database and settings into backups\.
func (a *App) Backup(progress func(done, total int)) (string, error) {
	dir := filepath.Join(a.Root, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dbCopy := filepath.Join(a.TmpDir, "backup.db")
	if err := a.Store.Backup(dbCopy); err != nil {
		return "", fmt.Errorf("couldn't copy the database: %v", err)
	}
	defer os.Remove(dbCopy)
	name := filepath.Join(dir, "GifHound-backup-"+time.Now().Format("2006-01-02-1504")+".zip")
	part := name + ".part"
	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	ents, _ := os.ReadDir(a.Store.lib)
	total := len(ents) + 2
	n := 0
	put := func(src, dst string, method uint16) error {
		in, err := os.Open(src)
		if err != nil {
			return err
		}
		defer in.Close()
		st, _ := in.Stat()
		h := &zip.FileHeader{Name: dst, Method: method}
		h.Modified = st.ModTime()
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, in)
		n++
		progress(n, total)
		return err
	}
	fail := func(err error) (string, error) {
		zw.Close()
		f.Close()
		os.Remove(part)
		return "", err
	}
	if err := put(dbCopy, "data/gifhound.db", zip.Deflate); err != nil {
		return fail(err)
	}
	if _, err := os.Stat(filepath.Join(a.DataDir, "settings.json")); err == nil {
		if err := put(filepath.Join(a.DataDir, "settings.json"), "data/settings.json", zip.Deflate); err != nil {
			return fail(err)
		}
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		// GIF/MP4 are already compressed: store them as-is, it's much faster
		if err := put(filepath.Join(a.Store.lib, e.Name()), "library/"+e.Name(), zip.Store); err != nil {
			return fail(err)
		}
	}
	readme := "GifHound backup " + time.Now().Format("2006-01-02 15:04") + "\r\n\r\nTo restore: close GifHound, then unzip this into the GifHound folder\r\n(next to GifHound.exe) and allow it to replace the files.\r\n"
	if w, err := zw.Create("RESTORE.txt"); err == nil {
		io.WriteString(w, readme)
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(part)
		return "", err
	}
	return name, os.Rename(part, name)
}
