// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"archive/zip"
	"encoding/base64"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Found is one GIF link discovered in an import.
type Found struct {
	URL   string `json:"url"`
	Group string `json:"group"` // favorites, messages, other
	Where string `json:"where"` // first file it was seen in
	Count int    `json:"count"`
	Have  bool   `json:"have"`
}

var (
	urlRe = regexp.MustCompile(`https?://[^\s"'<>\\\x00-\x1f\x7f-\x{9f}]+`)
	b64Re = regexp.MustCompile(`[A-Za-z0-9+/_-]{200,}={0,2}`)
)

// gifLink says whether a URL looks like a GIF or short looping clip.
func gifLink(u string) bool {
	l := strings.ToLower(u)
	host := l
	if i := strings.Index(l, "://"); i >= 0 {
		host = l[i+3:]
	}
	if i := strings.IndexAny(host, "/?#"); i >= 0 {
		host = host[:i]
	}
	p := l
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	switch {
	case host == "tenor.com" || host == "www.tenor.com":
		return strings.Contains(p, "/view/")
	case strings.HasSuffix(host, "tenor.com"): // media.tenor.com, c.tenor.com
		return true
	case strings.HasSuffix(host, "giphy.com"):
		return strings.Contains(p, "/gifs/") || strings.Contains(p, "/media/") || strings.Contains(p, "/stickers/") || strings.HasSuffix(p, ".gif")
	case strings.HasSuffix(host, "imgur.com"):
		return strings.HasSuffix(p, ".gif") || strings.HasSuffix(p, ".gifv")
	case strings.Contains(host, "discordapp.") || strings.Contains(host, "discord.com"):
		return strings.HasSuffix(p, ".gif") || strings.HasSuffix(p, ".mp4") || strings.HasSuffix(p, ".webm")
	}
	return strings.HasSuffix(p, ".gif") || strings.HasSuffix(p, ".gifv")
}

func cleanFoundURL(u string) string {
	u = strings.TrimRight(u, ".,);]}>'\"")
	u = strings.ReplaceAll(u, `&`, "&")
	u = strings.ReplaceAll(u, `\/`, "/")
	if strings.HasSuffix(strings.ToLower(u), ".gifv") {
		u = u[:len(u)-1] // imgur .gifv → .gif
	}
	return u
}

type scanner struct {
	found map[string]*Found
	have  func(string) bool
}

func (s *scanner) add(u, group, where string) {
	u = cleanFoundURL(u)
	if !gifLink(u) {
		return
	}
	key := normURL(u)
	f := s.found[key]
	if f == nil {
		f = &Found{URL: u, Group: group, Where: where, Have: s.have != nil && s.have(u)}
		s.found[key] = f
	}
	f.Count++
	if group == "favorites" {
		f.Group = "favorites"
	}
}

func groupFor(name string) string {
	l := strings.ToLower(name)
	switch {
	case strings.Contains(l, "messages/") || strings.Contains(l, "messages\\"):
		return "messages"
	case strings.Contains(l, "account/") || strings.Contains(l, "user.json") || strings.Contains(l, "settings"):
		return "favorites"
	}
	return "other"
}

// scanText pulls links out of text, and out of long base64 blobs
// (Discord stores favourite GIFs inside an encoded settings blob).
func (s *scanner) scanText(name string, b []byte) {
	g := groupFor(name)
	for _, m := range urlRe.FindAll(b, -1) {
		s.add(string(m), g, name)
	}
	for _, m := range b64Re.FindAll(b, -1) {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			dec, err := enc.DecodeString(string(m))
			if err != nil {
				continue
			}
			for _, u := range urlRe.FindAll(dec, -1) {
				s.add(string(u), "favorites", name+" (encoded settings)")
			}
			break
		}
	}
}

func textual(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".json", ".csv", ".txt", ".html", ".htm", ".md", ".log", ".tsv", ".xml", "":
		return true
	}
	return false
}

// ScanZip reads a data package (or any zip) and lists the GIF links inside it.
func ScanZip(r io.ReaderAt, size int64, have func(string) bool) ([]*Found, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return nil, err
	}
	s := &scanner{found: map[string]*Found{}, have: have}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !textual(f.Name) || f.UncompressedSize64 > 512<<20 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		s.scanText(f.Name, b)
	}
	return s.list(), nil
}

// ScanText lists GIF links in pasted text or a single file.
func ScanText(name string, b []byte, have func(string) bool) []*Found {
	s := &scanner{found: map[string]*Found{}, have: have}
	s.scanText(name, b)
	return s.list()
}

func (s *scanner) list() []*Found {
	out := make([]*Found, 0, len(s.found))
	for _, f := range s.found {
		out = append(out, f)
	}
	rank := map[string]int{"favorites": 0, "other": 1, "messages": 2}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Group] != rank[b.Group] {
			return rank[a.Group] < rank[b.Group]
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.URL < b.URL
	})
	return out
}
