// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"database/sql"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Gif is one saved file plus its metadata.
type Gif struct {
	ID       int64    `json:"id"`
	Hash     string   `json:"hash"`
	File     string   `json:"file"` // name inside library/
	Ext      string   `json:"ext"`
	Title    string   `json:"title"`
	Source   string   `json:"source"` // discord, tenor, giphy, link, file, import
	URL      string   `json:"url"`    // where it was downloaded from
	PageURL  string   `json:"pageUrl"`
	Added    int64    `json:"added"`
	Size     int64    `json:"size"`
	Width    int      `json:"width"`
	Height   int      `json:"height"`
	DHash    string   `json:"dhash"`
	Uses     int      `json:"uses"`
	LastUsed int64    `json:"lastUsed"`
	Fav      bool     `json:"fav"`
	Link     string   `json:"link"`     // original link: "" unchecked, "ok", "dead"
	LinkNote string   `json:"linkNote"` // why it's dead
	Checked  int64    `json:"checked"`
	Tags     []string `json:"tags"`
}

// Failed is a link that could not be rescued (yet).
type Failed struct {
	URL     string `json:"url"`
	Reason  string `json:"reason"`
	Source  string `json:"source"`
	Tries   int    `json:"tries"`
	LastTry int64  `json:"lastTry"`
}

type Store struct {
	mu  sync.Mutex
	db  *sql.DB
	lib string // library folder
	bin string // deleted files go here instead of being destroyed
}

const schema = `
CREATE TABLE IF NOT EXISTS gifs(
  id INTEGER PRIMARY KEY, hash TEXT UNIQUE NOT NULL, file TEXT NOT NULL, ext TEXT NOT NULL,
  title TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '',
  page_url TEXT NOT NULL DEFAULT '', added INTEGER NOT NULL, size INTEGER NOT NULL DEFAULT 0,
  width INTEGER NOT NULL DEFAULT 0, height INTEGER NOT NULL DEFAULT 0, dhash TEXT NOT NULL DEFAULT '',
  uses INTEGER NOT NULL DEFAULT 0, last_used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS tags(gif_id INTEGER NOT NULL REFERENCES gifs(id) ON DELETE CASCADE,
  tag TEXT NOT NULL, PRIMARY KEY(gif_id, tag));
CREATE INDEX IF NOT EXISTS tags_tag ON tags(tag);
CREATE TABLE IF NOT EXISTS urls(url TEXT PRIMARY KEY, gif_id INTEGER NOT NULL REFERENCES gifs(id) ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS failed(url TEXT PRIMARY KEY, reason TEXT NOT NULL, source TEXT NOT NULL DEFAULT '',
  tries INTEGER NOT NULL DEFAULT 1, last_try INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS not_dupes(a INTEGER NOT NULL, b INTEGER NOT NULL, PRIMARY KEY(a,b));
`

func OpenStore(dbPath, lib, bin string) (*Store, error) {
	for _, d := range []string{filepath.Dir(dbPath), lib, bin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dbPath)+
		"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	// columns added after 0.1
	for _, c := range []string{"fav INTEGER NOT NULL DEFAULT 0", "link_state TEXT NOT NULL DEFAULT ''",
		"link_note TEXT NOT NULL DEFAULT ''", "link_checked INTEGER NOT NULL DEFAULT 0"} {
		db.Exec(`ALTER TABLE gifs ADD COLUMN ` + c) // fails harmlessly when it already exists
	}
	return &Store{db: db, lib: lib, bin: bin}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Path(g *Gif) string { return filepath.Join(s.lib, g.File) }

const gifCols = `id,hash,file,ext,title,source,url,page_url,added,size,width,height,dhash,uses,last_used,fav,link_state,link_note,link_checked`

func scanGif(r interface{ Scan(...any) error }) (*Gif, error) {
	g := &Gif{}
	err := r.Scan(&g.ID, &g.Hash, &g.File, &g.Ext, &g.Title, &g.Source, &g.URL, &g.PageURL, &g.Added,
		&g.Size, &g.Width, &g.Height, &g.DHash, &g.Uses, &g.LastUsed, &g.Fav, &g.Link, &g.LinkNote, &g.Checked)
	return g, err
}

// All returns every gif with its tags.
func (s *Store) All() ([]*Gif, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT ` + gifCols + ` FROM gifs`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Gif
	byID := map[int64]*Gif{}
	for rows.Next() {
		g, err := scanGif(rows)
		if err != nil {
			return nil, err
		}
		g.Tags = []string{}
		out = append(out, g)
		byID[g.ID] = g
	}
	rows.Close()
	trows, err := s.db.Query(`SELECT gif_id, tag FROM tags ORDER BY tag`)
	if err != nil {
		return nil, err
	}
	defer trows.Close()
	for trows.Next() {
		var id int64
		var t string
		if err := trows.Scan(&id, &t); err != nil {
			return nil, err
		}
		if g := byID[id]; g != nil {
			g.Tags = append(g.Tags, t)
		}
	}
	return out, nil
}

func (s *Store) Get(id int64) (*Gif, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *Store) getLocked(id int64) (*Gif, error) {
	g, err := scanGif(s.db.QueryRow(`SELECT `+gifCols+` FROM gifs WHERE id=?`, id))
	if err != nil {
		return nil, err
	}
	g.Tags = []string{}
	rows, err := s.db.Query(`SELECT tag FROM tags WHERE gif_id=? ORDER BY tag`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var t string
		rows.Scan(&t)
		g.Tags = append(g.Tags, t)
	}
	return g, nil
}

func (s *Store) ByHash(hash string) (*Gif, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id int64
	if err := s.db.QueryRow(`SELECT id FROM gifs WHERE hash=?`, hash).Scan(&id); err != nil {
		return nil, err
	}
	return s.getLocked(id)
}

// ByURL finds the gif a link was already saved as (0 if none).
func (s *Store) ByURL(u string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var id int64
	s.db.QueryRow(`SELECT gif_id FROM urls WHERE url=?`, normURL(u)).Scan(&id)
	return id
}

// Insert adds a new gif row (file must already be in the library).
func (s *Store) Insert(g *Gif) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g.Added == 0 {
		g.Added = time.Now().Unix()
	}
	r, err := s.db.Exec(`INSERT INTO gifs(hash,file,ext,title,source,url,page_url,added,size,width,height,dhash)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, g.Hash, g.File, g.Ext, g.Title, g.Source, g.URL, g.PageURL, g.Added,
		g.Size, g.Width, g.Height, g.DHash)
	if err != nil {
		return err
	}
	g.ID, _ = r.LastInsertId()
	if err := s.addTagsLocked(g.ID, g.Tags); err != nil {
		return err
	}
	g.Tags = uniqTags(g.Tags)
	s.addURLsLocked(g.ID, g.URL, g.PageURL)
	return nil
}

func (s *Store) AddURLs(id int64, urls ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addURLsLocked(id, urls...)
}

func (s *Store) addURLsLocked(id int64, urls ...string) {
	for _, u := range urls {
		if u = normURL(u); u != "" {
			s.db.Exec(`INSERT OR IGNORE INTO urls(url,gif_id) VALUES(?,?)`, u, id)
			s.db.Exec(`DELETE FROM failed WHERE url=?`, u)
		}
	}
}

func (s *Store) AddTags(id int64, tags []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addTagsLocked(id, tags)
}

func (s *Store) addTagsLocked(id int64, tags []string) error {
	for _, t := range tags {
		if t = NormTag(t); t != "" {
			if _, err := s.db.Exec(`INSERT OR IGNORE INTO tags(gif_id,tag) VALUES(?,?)`, id, t); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) RemoveTags(id int64, tags []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range tags {
		if _, err := s.db.Exec(`DELETE FROM tags WHERE gif_id=? AND tag=?`, id, NormTag(t)); err != nil {
			return err
		}
	}
	return nil
}

// SetTags replaces a gif's tags.
func (s *Store) SetTags(id int64, tags []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM tags WHERE gif_id=?`, id); err != nil {
		return err
	}
	return s.addTagsLocked(id, tags)
}

func (s *Store) SetTitle(id int64, title string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE gifs SET title=? WHERE id=?`, strings.TrimSpace(title), id)
	return err
}

// SetMeta stores values the UI measures (size, fingerprint) when they are missing.
func (s *Store) SetMeta(id int64, w, h int, dhash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE gifs SET width=CASE WHEN ?>0 THEN ? ELSE width END,
		height=CASE WHEN ?>0 THEN ? ELSE height END, dhash=CASE WHEN ?<>'' THEN ? ELSE dhash END WHERE id=?`,
		w, w, h, h, dhash, dhash, id)
	return err
}

func (s *Store) MarkUsed(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Exec(`UPDATE gifs SET uses=uses+1, last_used=? WHERE id=?`, time.Now().Unix(), id)
}

// Delete moves the file to the bin folder and removes the row.
func (s *Store) Delete(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getLocked(id)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM gifs WHERE id=?`, id); err != nil {
		return err
	}
	src := filepath.Join(s.lib, g.File)
	if err := os.Rename(src, filepath.Join(s.bin, g.File)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Merge folds gif `drop` into `keep`: tags, links and use counts move over, then `drop` is deleted.
func (s *Store) Merge(keep, drop int64) error {
	if keep == drop {
		return fmt.Errorf("can't merge a gif with itself")
	}
	s.mu.Lock()
	k, err := s.getLocked(keep)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	d, err := s.getLocked(drop)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.addTagsLocked(keep, d.Tags)
	s.db.Exec(`UPDATE OR IGNORE urls SET gif_id=? WHERE gif_id=?`, keep, drop)
	s.db.Exec(`UPDATE gifs SET uses=uses+?, last_used=MAX(last_used,?) WHERE id=?`, d.Uses, d.LastUsed, keep)
	if k.Title == "" && d.Title != "" {
		s.db.Exec(`UPDATE gifs SET title=? WHERE id=?`, d.Title, keep)
	}
	s.mu.Unlock()
	return s.Delete(drop)
}

func (s *Store) NotDupe(a, b int64) {
	if a > b {
		a, b = b, a
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Exec(`INSERT OR IGNORE INTO not_dupes(a,b) VALUES(?,?)`, a, b)
}

// TagCount is one tag and how many gifs carry it.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

func (s *Store) Tags() ([]TagCount, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT tag, COUNT(*) c FROM tags GROUP BY tag ORDER BY c DESC, tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TagCount{}
	for rows.Next() {
		var t TagCount
		rows.Scan(&t.Tag, &t.Count)
		out = append(out, t)
	}
	return out, nil
}

func (s *Store) RenameTag(from, to string) error {
	from, to = NormTag(from), NormTag(to)
	if from == "" || to == "" {
		return fmt.Errorf("empty tag")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO tags(gif_id,tag) SELECT gif_id, ? FROM tags WHERE tag=?`, to, from); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM tags WHERE tag=?`, from)
	return err
}

func (s *Store) Fail(u, reason, source string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Exec(`INSERT INTO failed(url,reason,source,tries,last_try) VALUES(?,?,?,1,?)
		ON CONFLICT(url) DO UPDATE SET reason=excluded.reason, tries=tries+1, last_try=excluded.last_try`,
		normURL(u), reason, source, time.Now().Unix())
}

func (s *Store) ClearFailed(u string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u == "" {
		s.db.Exec(`DELETE FROM failed`)
	} else {
		s.db.Exec(`DELETE FROM failed WHERE url=?`, normURL(u))
	}
}

func (s *Store) FailedList() ([]Failed, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT url,reason,source,tries,last_try FROM failed ORDER BY last_try DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Failed{}
	for rows.Next() {
		var f Failed
		rows.Scan(&f.URL, &f.Reason, &f.Source, &f.Tries, &f.LastTry)
		out = append(out, f)
	}
	return out, nil
}

// DupePair is two gifs that look the same.
type DupePair struct {
	A    *Gif `json:"a"`
	B    *Gif `json:"b"`
	Dist int  `json:"dist"`
}

// Dupes finds visually similar gifs by their frame fingerprints.
func (s *Store) Dupes(maxDist int) ([]DupePair, error) {
	all, err := s.All()
	if err != nil {
		return nil, err
	}
	skip := map[[2]int64]bool{}
	s.mu.Lock()
	rows, err := s.db.Query(`SELECT a,b FROM not_dupes`)
	if err == nil {
		for rows.Next() {
			var a, b int64
			rows.Scan(&a, &b)
			skip[[2]int64{a, b}] = true
		}
		rows.Close()
	}
	s.mu.Unlock()
	type hv struct {
		g *Gif
		h uint64
	}
	var hs []hv
	for _, g := range all {
		// flat or near-blank frames fingerprint alike; leave them out
		if v, err := strconv.ParseUint(g.DHash, 16, 64); err == nil && g.DHash != "" && bits.OnesCount64(v) >= 6 && bits.OnesCount64(v) <= 58 {
			hs = append(hs, hv{g, v})
		}
	}
	out := []DupePair{}
	for i := range hs {
		for j := i + 1; j < len(hs); j++ {
			a, b := hs[i], hs[j]
			if a.g.ID > b.g.ID {
				a, b = b, a
			}
			if skip[[2]int64{a.g.ID, b.g.ID}] {
				continue
			}
			if d := bits.OnesCount64(a.h ^ b.h); d <= maxDist {
				out = append(out, DupePair{a.g, b.g, d})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Dist < out[j].Dist })
	return out, nil
}

// NormTag lowercases a tag and collapses its whitespace.
func NormTag(t string) string {
	t = strings.ToLower(strings.TrimSpace(t))
	t = strings.TrimPrefix(t, "#")
	t = strings.Join(strings.Fields(t), " ")
	if len(t) > 60 {
		t = t[:60]
	}
	return t
}

// normURL drops Discord's expiring signature params so the same attachment matches across refreshes.
func normURL(u string) string {
	u = strings.TrimSpace(u)
	if u == "" {
		return ""
	}
	if strings.Contains(u, "discordapp.") || strings.Contains(u, "discord.com") {
		if i := strings.IndexByte(u, '?'); i >= 0 {
			u = u[:i]
		}
	}
	return u
}

func uniqTags(in []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, t := range in {
		if t = NormTag(t); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Store) SetFav(id int64, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE gifs SET fav=? WHERE id=?`, on, id)
	return err
}

// SetLink records whether a gif's original link still works.
func (s *Store) SetLink(id int64, state, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.db.Exec(`UPDATE gifs SET link_state=?, link_note=?, link_checked=? WHERE id=?`, state, note, time.Now().Unix(), id)
}

// Backup writes a consistent copy of the database to path.
func (s *Store) Backup(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	os.Remove(path)
	_, err := s.db.Exec(`VACUUM INTO ?`, path)
	return err
}
