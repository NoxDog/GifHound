// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Updates come from the GitHub releases of the public repo. The new exe is
// downloaded into data\update (inside the GifHound folder), checked against
// the release's SHA256SUMS.txt, and then swapped in by the platform code.
// The library, database and settings are never touched.

var updateAPI = "https://api.github.com/repos/NoxDog/GifHound/releases/latest"

type UpdateInfo struct {
	Current string `json:"current"`
	Latest  string `json:"latest"`
	Newer   bool   `json:"newer"`
	Notes   string `json:"notes"`
	Page    string `json:"page"`
	Size    int64  `json:"size"`
	exeURL  string
	sumURL  string
}

var updateClient = &http.Client{Timeout: 5 * time.Minute}

// versionParts turns "v0.3.2" into [0 3 2]; anything unparsable counts as 0.
func versionParts(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}

func newerVersion(latest, current string) bool {
	a, b := versionParts(latest), versionParts(current)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func (a *App) CheckUpdate() (UpdateInfo, error) {
	info := UpdateInfo{Current: appVersion}
	req, _ := http.NewRequest("GET", updateAPI, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "GifHound/"+appVersion)
	resp, err := updateClient.Do(req)
	if err != nil {
		return info, fmt.Errorf("couldn't reach GitHub. Check your internet connection")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return info, fmt.Errorf("GitHub asked us to wait a bit. Try again in an hour")
	}
	if resp.StatusCode != 200 {
		return info, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	var rel struct {
		Tag    string `json:"tag_name"`
		Body   string `json:"body"`
		Page   string `json:"html_url"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			Size int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return info, fmt.Errorf("GitHub's answer didn't make sense: %v", err)
	}
	info.Latest = strings.TrimPrefix(rel.Tag, "v")
	info.Notes = rel.Body
	info.Page = rel.Page
	for _, as := range rel.Assets {
		switch strings.ToLower(as.Name) {
		case "gifhound.exe":
			info.exeURL, info.Size = as.URL, as.Size
		case "sha256sums.txt":
			info.sumURL = as.URL
		}
	}
	info.Newer = newerVersion(rel.Tag, appVersion) && info.exeURL != ""
	return info, nil
}

func updateGet(u string) (*http.Response, error) {
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "GifHound/"+appVersion)
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download failed: %v", err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("download failed: %s", resp.Status)
	}
	return resp, nil
}

// DownloadUpdate fetches and verifies the latest exe. It returns the path of
// the verified file in data\update, ready for the platform to swap in.
func (a *App) DownloadUpdate(progress func(done, total int64)) (string, UpdateInfo, error) {
	info, err := a.CheckUpdate()
	if err != nil {
		return "", info, err
	}
	if !info.Newer {
		return "", info, fmt.Errorf("you already have the latest version")
	}
	want := ""
	if info.sumURL != "" {
		resp, err := updateGet(info.sumURL)
		if err != nil {
			return "", info, err
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) == 2 && strings.EqualFold(strings.TrimPrefix(f[1], "*"), "GifHound.exe") {
				want = strings.ToLower(f[0])
			}
		}
	}
	if want == "" {
		return "", info, fmt.Errorf("the release has no checksum, so GifHound won't install it. Download it from the release page instead")
	}
	dir := filepath.Join(a.DataDir, "update")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", info, err
	}
	dst := filepath.Join(dir, "GifHound.exe")
	part := dst + ".part"
	resp, err := updateGet(info.exeURL)
	if err != nil {
		return "", info, err
	}
	defer resp.Body.Close()
	f, err := os.Create(part)
	if err != nil {
		return "", info, err
	}
	h := sha256.New()
	total := resp.ContentLength
	if total <= 0 {
		total = info.Size
	}
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				f.Close()
				os.Remove(part)
				return "", info, err
			}
			h.Write(buf[:n])
			done += int64(n)
			progress(done, total)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			os.Remove(part)
			return "", info, fmt.Errorf("download stopped: %v", rerr)
		}
	}
	f.Close()
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		os.Remove(part)
		return "", info, fmt.Errorf("the download didn't match the release's checksum, so it wasn't installed. Try again")
	}
	os.Remove(dst)
	if err := os.Rename(part, dst); err != nil {
		return "", info, err
	}
	return dst, info, nil
}

// CleanupUpdate removes data\update (the downloaded exe and the old copy that
// was moved aside). The old copy may still be closing, so it retries.
func (a *App) CleanupUpdate() {
	dir := filepath.Join(a.DataDir, "update")
	for i := 0; i < 40; i++ {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return
		}
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(time.Second)
	}
}
