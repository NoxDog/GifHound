// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"sort"
	"strings"
	"unicode"
)

// Query terms: words match tags (exact beats prefix), titles and link words.
// "two words" in quotes is one term, -word excludes, is:untagged / is:video / is:gif filter.
func parseQuery(q string) (inc, exc, flags []string) {
	var cur strings.Builder
	quoted := false
	flush := func() {
		t := strings.TrimSpace(cur.String())
		cur.Reset()
		if t == "" || t == "-" {
			return
		}
		switch {
		case strings.HasPrefix(t, "is:"):
			flags = append(flags, t[3:])
		case strings.HasPrefix(t, "-") && len(t) > 1:
			exc = append(exc, NormTag(t[1:]))
		default:
			inc = append(inc, NormTag(t))
		}
	}
	for _, r := range q {
		switch {
		case r == '"':
			quoted = !quoted
			if !quoted {
				flush()
			}
		case unicode.IsSpace(r) && !quoted:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return
}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// termScore: 0 = no match.
func termScore(g *Gif, t string) int {
	best := 0
	for _, tag := range g.Tags {
		switch {
		case tag == t:
			return 100
		case strings.HasPrefix(tag, t):
			best = max(best, 60)
		case strings.Contains(" "+tag, " "+t):
			best = max(best, 50)
		case len(t) >= 3 && strings.Contains(tag, t):
			best = max(best, 25)
		}
	}
	if best > 0 {
		return best
	}
	if title := strings.ToLower(g.Title); title != "" && strings.Contains(title, t) {
		return 40
	}
	for _, w := range words(g.PageURL + " " + g.URL) {
		if strings.HasPrefix(w, t) && len(t) >= 2 {
			return 10
		}
	}
	return 0
}

func isVideo(g *Gif) bool { return g.Ext == "mp4" || g.Ext == "webm" }

// Search filters and orders gifs. sortBy: "relevance" (default with a query), "recent", "used", "newest".
func Search(all []*Gif, q, sortBy string) []*Gif {
	inc, exc, flags := parseQuery(q)
	type hit struct {
		g     *Gif
		score int
	}
	hits := make([]hit, 0, len(all))
outer:
	for _, g := range all {
		for _, f := range flags {
			switch f {
			case "untagged":
				if len(g.Tags) > 0 {
					continue outer
				}
			case "video":
				if !isVideo(g) {
					continue outer
				}
			case "gif":
				if g.Ext != "gif" {
					continue outer
				}
			case "fav", "favorite", "favourite":
				if !g.Fav {
					continue outer
				}
			case "sent", "used":
				if g.Uses == 0 {
					continue outer
				}
			case "dead", "rescued":
				if g.Link != "dead" {
					continue outer
				}
			}
		}
		for _, t := range exc {
			for _, tag := range g.Tags {
				if tag == t || strings.HasPrefix(tag, t) {
					continue outer
				}
			}
		}
		score := 0
		for _, t := range inc {
			s := termScore(g, t)
			if s == 0 {
				continue outer
			}
			score += s
		}
		hits = append(hits, hit{g, score})
	}
	if sortBy == "" {
		sortBy = "relevance"
	}
	if sortBy == "relevance" && len(inc) == 0 {
		sortBy = "recent"
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		switch sortBy {
		case "relevance":
			if a.score != b.score {
				return a.score > b.score
			}
			if a.g.Uses != b.g.Uses {
				return a.g.Uses > b.g.Uses
			}
		case "used":
			if a.g.Uses != b.g.Uses {
				return a.g.Uses > b.g.Uses
			}
		case "recent":
			if a.g.LastUsed != b.g.LastUsed {
				return a.g.LastUsed > b.g.LastUsed
			}
		}
		return a.g.Added > b.g.Added || (a.g.Added == b.g.Added && a.g.ID > b.g.ID)
	})
	out := make([]*Gif, len(hits))
	for i, h := range hits {
		out[i] = h.g
	}
	return out
}

// Suggest returns tags starting with (then containing) prefix, most used first.
func Suggest(tags []TagCount, prefix string, n int) []TagCount {
	p := NormTag(prefix)
	out := []TagCount{}
	if p == "" {
		if len(tags) > n {
			return tags[:n]
		}
		return tags
	}
	for _, t := range tags {
		if strings.HasPrefix(t.Tag, p) {
			out = append(out, t)
		}
	}
	for _, t := range tags {
		if !strings.HasPrefix(t.Tag, p) && strings.Contains(t.Tag, p) {
			out = append(out, t)
		}
	}
	if len(out) > n {
		out = out[:n]
	}
	return out
}
