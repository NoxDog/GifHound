// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"image/gif"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxDownload = 200 << 20

var httpClient = &http.Client{Timeout: 90 * time.Second}

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36 GifHound/1.0"

// resolved is what a link points at.
type resolved struct {
	media  string   // direct file URL
	page   string   // page it came from, if any
	tags   []string // words taken from the link
	source string
}

var stopWords = map[string]bool{"gif": true, "gifs": true, "the": true, "a": true, "an": true, "of": true, "and": true,
	"to": true, "in": true, "on": true, "is": true, "it": true, "tenor": true, "giphy": true, "view": true, "media": true,
	"mp4": true, "webp": true, "webm": true, "png": true, "jpg": true, "for": true, "with": true, "my": true, "me": true,
	"i": true, "you": true, "animation": true, "file": true, "image": true, "unknown": true, "video": true, "tenor.gif": true, "giphy.gif": true}

var hexish = regexp.MustCompile(`^[0-9a-f]{6,}$|^[0-9]+$|^[a-z0-9]{12,}$`)

// slugTags turns "cat-dance-happy-gif-1234" into [cat dance happy].
func slugTags(slug string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(slug), func(r rune) bool {
		return r == '-' || r == '_' || r == ' ' || r == '.' || r == '+' || r == '%'
	}) {
		if len(w) < 2 || stopWords[w] || hexish.MatchString(w) || seen[w] {
			continue
		}
		seen[w] = true
		out = append(out, w)
	}
	return out
}

func sourceOf(host string) string {
	switch {
	case strings.Contains(host, "tenor"):
		return "tenor"
	case strings.Contains(host, "giphy"):
		return "giphy"
	case strings.Contains(host, "discord"):
		return "discord"
	case strings.Contains(host, "telegram") || host == "t.me":
		return "telegram"
	}
	return "link"
}

var giphyID = regexp.MustCompile(`([A-Za-z0-9]{8,})$`)

func resolve(raw string) (resolved, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return resolved{}, fmt.Errorf("not a web link")
	}
	host := strings.ToLower(u.Hostname())
	r := resolved{media: u.String(), source: sourceOf(host)}
	base := path.Base(u.Path)
	switch {
	case host == "tenor.com" || host == "www.tenor.com":
		// tenor.com/view/cat-dance-gif-123456 → read the page for the real file
		r.page = u.String()
		if strings.Contains(u.Path, "/view/") {
			r.tags = slugTags(base)
		}
		r.media = ""
	case strings.HasSuffix(host, "giphy.com") && (host == "giphy.com" || host == "www.giphy.com"):
		// giphy.com/gifs/funny-cat-AbCdEf123 → media.giphy.com/media/<id>/giphy.gif
		r.page = u.String()
		slug := strings.TrimSuffix(base, "/")
		if (strings.Contains(u.Path, "/gifs/") || strings.Contains(u.Path, "/stickers/")) && giphyID.MatchString(slug) {
			id := slug
			if i := strings.LastIndex(slug, "-"); i >= 0 {
				id = slug[i+1:]
				r.tags = slugTags(slug[:i])
			}
			r.media = "https://media.giphy.com/media/" + id + "/giphy.gif"
		} else {
			r.media = ""
		}
	case strings.HasSuffix(host, "giphy.com"):
		// media.giphy.com/media/<id>/giphy.webp → prefer the .gif
		if parts := strings.Split(strings.Trim(u.Path, "/"), "/"); len(parts) >= 2 && parts[0] == "media" {
			id := parts[1]
			if strings.HasPrefix(id, "v1.") && len(parts) >= 3 {
				id = parts[2]
			}
			r.media = "https://media.giphy.com/media/" + id + "/giphy.gif"
		}
	case strings.HasSuffix(host, "tenor.com"):
		r.tags = slugTags(strings.TrimSuffix(base, path.Ext(base)))
	case strings.Contains(host, "discordapp.") || strings.Contains(host, "discord.com"):
		// media proxy links sometimes force webp; ask for the original
		q := u.Query()
		if q.Get("format") == "webp" {
			q.Del("format")
			u.RawQuery = q.Encode()
			r.media = u.String()
		}
		r.tags = slugTags(strings.TrimSuffix(base, path.Ext(base)))
	default:
		r.tags = slugTags(strings.TrimSuffix(base, path.Ext(base)))
	}
	return r, nil
}

var (
	metaRe = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	attrRe = regexp.MustCompile(`(?is)(property|name|itemprop|content)\s*=\s*("([^"]*)"|'([^']*)')`)
)

// pageMedia picks the best animated file a page advertises.
func pageMedia(body []byte) (string, string) {
	found := map[string]string{}
	title := ""
	for _, tag := range metaRe.FindAll(body, -1) {
		var key, content string
		for _, a := range attrRe.FindAllSubmatch(tag, -1) {
			v := string(a[3]) + string(a[4])
			if strings.EqualFold(string(a[1]), "content") {
				content = html.UnescapeString(v)
			} else {
				key = strings.ToLower(v)
			}
		}
		if key != "" && content != "" {
			if _, ok := found[key]; !ok {
				found[key] = content
			}
		}
	}
	title = found["og:title"]
	if title == "" {
		title = found["twitter:title"]
	}
	// a real .gif first (it loops in Discord), then video, then any image
	for _, k := range []string{"og:image", "og:image:url", "twitter:image", "og:video", "og:video:url", "og:video:secure_url", "twitter:player:stream", "contenturl"} {
		if v := found[k]; v != "" && strings.Contains(strings.ToLower(v), ".gif") {
			return v, title
		}
	}
	for _, k := range []string{"og:video", "og:video:url", "og:video:secure_url", "twitter:player:stream", "contenturl", "og:image", "og:image:url", "twitter:image"} {
		if v := found[k]; v != "" {
			return v, title
		}
	}
	return "", title
}

func get(u string) (*http.Response, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/gif,video/mp4,image/webp,video/webm,image/*,video/*,text/html;q=0.8,*/*;q=0.5")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, friendlyNetErr(err)
	}
	if resp.StatusCode >= 400 {
		resp.Body.Close()
		switch resp.StatusCode {
		case 404, 410:
			if strings.Contains(u, "discordapp.") {
				return nil, fmt.Errorf("link expired or deleted (Discord %d)", resp.StatusCode)
			}
			return nil, fmt.Errorf("link is dead (%d)", resp.StatusCode)
		case 401, 403:
			if strings.Contains(u, "discordapp.") {
				return nil, fmt.Errorf("Discord link expired (%d). Post it in Discord once to refresh it, then copy the new link", resp.StatusCode)
			}
			return nil, fmt.Errorf("access denied (%d)", resp.StatusCode)
		}
		return nil, fmt.Errorf("server said %s", resp.Status)
	}
	return resp, nil
}

func friendlyNetErr(err error) error {
	s := err.Error()
	switch {
	case strings.Contains(s, "no such host"):
		return fmt.Errorf("site not found")
	case strings.Contains(s, "timeout"):
		return fmt.Errorf("timed out")
	}
	return err
}

// mediaKind sniffs a file's real type.
func mediaKind(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("GIF8")):
		return "gif"
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "webp"
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return "mp4"
	case bytes.HasPrefix(head, []byte{0x1A, 0x45, 0xDF, 0xA3}):
		return "webm"
	case bytes.HasPrefix(head, []byte{0x89, 'P', 'N', 'G'}):
		return "png"
	case bytes.HasPrefix(head, []byte{0xFF, 0xD8, 0xFF}):
		return "jpg"
	}
	return ""
}

var errNotMedia = errors.New("that link isn't a GIF or video")

// Fetcher downloads links into the library, a few at a time.
type Fetcher struct {
	app   *App
	mu    sync.Mutex
	queue chan *Job
	next  int64
	jobs  map[int64]*Job
}

// Job is one link being saved.
type Job struct {
	ID     int64    `json:"id"`
	URL    string   `json:"url"`
	Source string   `json:"source"`
	Tags   []string `json:"tags,omitempty"`
	State  string   `json:"state"` // queued, working, done, dup, failed
	Error  string   `json:"error,omitempty"`
	GifID  int64    `json:"gifId,omitempty"`
}

func NewFetcher(app *App, workers int) *Fetcher {
	f := &Fetcher{app: app, queue: make(chan *Job, 10000), jobs: map[int64]*Job{}}
	for i := 0; i < workers; i++ {
		go f.worker()
	}
	return f
}

// Add queues a link. extraTags are added to whatever the link itself suggests.
func (f *Fetcher) Add(u, source string, extraTags []string) *Job {
	f.mu.Lock()
	f.next++
	j := &Job{ID: f.next, URL: strings.TrimSpace(u), Source: source, Tags: extraTags, State: "queued"}
	f.jobs[j.ID] = j
	f.mu.Unlock()
	f.emit(j)
	f.queue <- j
	return j
}

func (f *Fetcher) emit(j *Job) {
	f.mu.Lock()
	c := *j
	f.mu.Unlock()
	f.app.Emit("job", c)
}

func (f *Fetcher) set(j *Job, state, errText string, gifID int64) {
	f.mu.Lock()
	j.State, j.Error, j.GifID = state, errText, gifID
	f.mu.Unlock()
	f.emit(j)
}

func (f *Fetcher) worker() {
	for j := range f.queue {
		f.set(j, "working", "", 0)
		g, dup, err := f.app.SaveLink(j.URL, j.Source, j.Tags)
		switch {
		case err != nil:
			f.app.Store.Fail(j.URL, err.Error(), j.Source)
			f.set(j, "failed", err.Error(), 0)
		case dup:
			f.set(j, "dup", "", g.ID)
		default:
			f.set(j, "done", "", g.ID)
		}
		f.app.Emit("library", nil)
	}
}

// SaveLink downloads one link and stores it. dup = it was already in the library.
func (a *App) SaveLink(link, source string, extra []string) (*Gif, bool, error) {
	link = strings.TrimSpace(link)
	if id := a.Store.ByURL(link); id != 0 {
		a.Store.AddTags(id, extra)
		g, err := a.Store.Get(id)
		return g, true, err
	}
	r, err := resolve(link)
	if err != nil {
		return nil, false, err
	}
	if source == "" {
		source = r.source
	}
	title := ""
	if r.media == "" { // a page: find its file
		resp, err := get(r.page)
		if err != nil {
			return nil, false, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if k := mediaKind(body); k != "" {
			r.media = r.page
		} else {
			m, t := pageMedia(body)
			if m == "" {
				return nil, false, fmt.Errorf("couldn't find a GIF on that page")
			}
			r.media, title = m, t
			if id := a.Store.ByURL(m); id != 0 {
				a.Store.AddURLs(id, link)
				a.Store.AddTags(id, extra)
				g, err := a.Store.Get(id)
				return g, true, err
			}
		}
	}
	resp, err := get(r.media)
	if err != nil {
		return nil, false, err
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/html") && r.page == "" {
		// a plain web page that wasn't recognised: look inside it
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		m, t := pageMedia(body)
		if m == "" {
			return nil, false, fmt.Errorf("couldn't find a GIF on that page")
		}
		r.page, title = link, t
		resp.Body.Close()
		resp, err = get(m)
		if err != nil {
			return nil, false, err
		}
		defer resp.Body.Close()
		r.media = m
	}
	tags := append(append([]string{}, r.tags...), extra...)
	g, dup, err := a.saveStream(resp.Body, Gif{Source: source, URL: r.media, PageURL: r.page, Title: cleanTitle(title)}, tags)
	if err != nil {
		return nil, false, err
	}
	a.Store.AddURLs(g.ID, link, r.media, r.page)
	return g, dup, nil
}

func cleanTitle(t string) string {
	t = strings.TrimSpace(t)
	for _, suf := range []string{" - Discover & Share GIFs", " GIF - Find & Share on GIPHY", " | Tenor", " - GIPHY"} {
		t = strings.TrimSuffix(t, suf)
	}
	for _, suf := range []string{" GIF", " Gif"} {
		t = strings.TrimSuffix(t, suf)
	}
	if len(t) > 120 {
		t = t[:120]
	}
	return t
}

// saveStream writes a file into the library under its content hash.
func (a *App) saveStream(rd io.Reader, meta Gif, tags []string) (*Gif, bool, error) {
	tmp, err := os.CreateTemp(a.TmpDir, "dl-*")
	if err != nil {
		return nil, false, err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(rd, maxDownload+1))
	tmp.Close()
	if err != nil {
		return nil, false, fmt.Errorf("download cut off: %v", err)
	}
	if n > maxDownload {
		return nil, false, fmt.Errorf("file is over 200 MB")
	}
	head := make([]byte, 64)
	if fh, err := os.Open(tmp.Name()); err == nil {
		io.ReadFull(fh, head)
		fh.Close()
	}
	kind := mediaKind(head)
	if kind == "" || kind == "png" || kind == "jpg" {
		return nil, false, errNotMedia
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if g, err := a.Store.ByHash(sum); err == nil {
		a.Store.AddTags(g.ID, tags)
		if g.Title == "" && meta.Title != "" {
			a.Store.SetTitle(g.ID, meta.Title)
		}
		return g, true, nil
	}
	name := sum[:20] + "." + kind
	dst := filepath.Join(a.Store.lib, name)
	if err := moveFile(tmp.Name(), dst); err != nil {
		return nil, false, err
	}
	g := meta
	g.Hash, g.File, g.Ext, g.Size, g.Tags = sum, name, kind, n, tags
	if kind == "gif" {
		if fh, err := os.Open(dst); err == nil {
			if c, err := gif.DecodeConfig(fh); err == nil {
				g.Width, g.Height = c.Width, c.Height
			}
			fh.Close()
		}
	}
	if err := a.Store.Insert(&g); err != nil {
		os.Remove(dst)
		return nil, false, err
	}
	return &g, false, nil
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
