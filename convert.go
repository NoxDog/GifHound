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
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ffmpegPath finds ffmpeg in the app's tools folder (or on PATH).
func (a *App) ffmpegPath() string {
	for _, n := range []string{"ffmpeg.exe", "ffmpeg"} {
		p := filepath.Join(a.Root, "tools", n)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9 _\-]+`)

// friendlyName is what the file is called when it lands in Discord.
func friendlyName(g *Gif) string {
	base := g.Title
	if base == "" && len(g.Tags) > 0 {
		base = strings.Join(g.Tags[:min(3, len(g.Tags))], " ")
	}
	base = strings.TrimSpace(unsafeName.ReplaceAllString(base, ""))
	base = strings.Join(strings.Fields(base), "-")
	if len(base) > 40 {
		base = base[:40]
	}
	if base == "" {
		base = "gif"
	}
	return base
}

// PrepareSend makes the file that gets copied or dragged: a nicely named copy,
// converted to a real looping GIF and squeezed under the size limit when asked.
func (a *App) PrepareSend(g *Gif, asGif bool) (string, string, error) {
	src := a.Store.Path(g)
	dir := filepath.Join(a.DataDir, "send")
	os.MkdirAll(dir, 0o755)
	limit := int64(a.Settings().MaxSendMB * 1024 * 1024)
	needConvert := asGif && (g.Ext != "gif" || (limit > 0 && g.Size > limit))
	if needConvert {
		ff := a.ffmpegPath()
		if ff == "" {
			needConvert = false
		} else {
			dst := filepath.Join(dir, friendlyName(g)+".gif")
			cache := filepath.Join(a.DataDir, "cache", fmt.Sprintf("%s-%d.gif", g.Hash[:20], limit))
			if st, err := os.Stat(cache); err != nil || st.Size() == 0 {
				os.MkdirAll(filepath.Dir(cache), 0o755)
				if err := a.toGif(ff, src, cache, limit, g.Width); err != nil {
					return "", "", err
				}
			}
			os.Remove(dst)
			if err := linkOrCopy(cache, dst); err != nil {
				return "", "", err
			}
			return dst, "", nil
		}
	}
	dst := filepath.Join(dir, friendlyName(g)+"."+g.Ext)
	os.Remove(dst)
	if err := linkOrCopy(src, dst); err != nil {
		return "", "", err
	}
	note := ""
	if asGif && g.Ext != "gif" && a.ffmpegPath() == "" {
		note = "Sent as video: install ffmpeg in Settings to send it as a looping GIF."
	}
	return dst, note, nil
}

func linkOrCopy(src, dst string) error {
	if err := os.Link(src, dst); err == nil {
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
		return err
	}
	return out.Close()
}

// toGif converts with a per-file palette, stepping quality down until it fits.
func (a *App) toGif(ff, src, dst string, limit int64, width int) error {
	steps := []struct{ fps, w int }{{24, 480}, {20, 400}, {15, 360}, {12, 300}, {10, 240}, {8, 200}}
	var lastErr error
	for _, s := range steps {
		w := s.w
		if width > 0 && width < w {
			w = width
		}
		tmp := dst + ".tmp.gif"
		vf := fmt.Sprintf("fps=%d,scale='min(%d,iw)':-2:flags=lanczos,split[a][b];[a]palettegen=stats_mode=diff:max_colors=200[p];[b][p]paletteuse=dither=bayer:bayer_scale=4:diff_mode=rectangle", s.fps, w)
		cmd := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-y", "-i", src, "-vf", vf, "-loop", "0", tmp)
		hideConsole(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			os.Remove(tmp)
			lastErr = fmt.Errorf("conversion failed: %s", strings.TrimSpace(string(out)))
			continue
		}
		st, err := os.Stat(tmp)
		if err != nil {
			return err
		}
		if limit <= 0 || st.Size() <= limit || s == steps[len(steps)-1] {
			return os.Rename(tmp, dst)
		}
		os.Remove(tmp)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("couldn't fit it under the size limit")
	}
	return lastErr
}

const ffmpegZipURL = "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip"

// InstallFfmpeg downloads ffmpeg.exe into the app's tools folder (Windows only).
func (a *App) InstallFfmpeg(progress func(done, total int64)) error {
	dir := filepath.Join(a.Root, "tools")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", ffmpegZipURL, nil)
	req.Header.Set("User-Agent", userAgent)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", resp.Status)
	}
	tmp, err := os.CreateTemp(a.TmpDir, "ffmpeg-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := tmp.Write(buf[:n]); err != nil {
				tmp.Close()
				return err
			}
			done += int64(n)
			progress(done, resp.ContentLength)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			tmp.Close()
			return rerr
		}
	}
	tmp.Close()
	zr, err := zip.OpenReader(tmp.Name())
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/bin/ffmpeg.exe") {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			out, err := os.Create(filepath.Join(dir, "ffmpeg.exe"))
			if err != nil {
				rc.Close()
				return err
			}
			_, err = io.Copy(out, rc)
			rc.Close()
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			return err
		}
	}
	return fmt.Errorf("ffmpeg.exe wasn't in the download")
}
