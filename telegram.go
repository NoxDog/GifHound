// GifHound — tagged GIF library for Windows
// Copyright (C) 2026 NightHound Dev (NoxDog)
// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
)

// Telegram import: logs in with the user's own API ID (from my.telegram.org)
// and copies their saved GIFs (the GIF panel) into the library. The login is
// kept in data\telegram.session so the next import needs no code.

type TGStatus struct {
	State    string `json:"state"` // idle, connecting, code, password, downloading, done, error
	Message  string `json:"message,omitempty"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
	Saved    int    `json:"saved"`
	Dup      int    `json:"dup"`
	Failed   int    `json:"failed"`
	LoggedIn bool   `json:"loggedIn"`
	APIID    string `json:"apiId"`
	Phone    string `json:"phone"`
}

type tgConfig struct {
	APIID   int    `json:"apiId"`
	APIHash string `json:"apiHash"`
	Phone   string `json:"phone"`
}

type TGImport struct {
	app    *App
	mu     sync.Mutex
	st     TGStatus
	code   chan string
	pass   chan string
	cancel context.CancelFunc
}

func (t *TGImport) sessionPath() string { return filepath.Join(t.app.DataDir, "telegram.session") }
func (t *TGImport) configPath() string  { return filepath.Join(t.app.DataDir, "telegram.json") }

func (t *TGImport) config() tgConfig {
	var c tgConfig
	if b, err := os.ReadFile(t.configPath()); err == nil {
		json.Unmarshal(b, &c)
	}
	return c
}

func (t *TGImport) Status() TGStatus {
	t.mu.Lock()
	st := t.st
	t.mu.Unlock()
	if st.State == "" {
		st.State = "idle"
	}
	c := t.config()
	if c.APIID != 0 {
		st.APIID = strconv.Itoa(c.APIID)
	}
	st.Phone = c.Phone
	if fi, err := os.Stat(t.sessionPath()); err == nil && fi.Size() > 0 {
		st.LoggedIn = true
	}
	return st
}

func (t *TGImport) update(f func(*TGStatus)) {
	t.mu.Lock()
	f(&t.st)
	t.mu.Unlock()
	t.app.Emit("tg", t.Status())
}

func (t *TGImport) busy() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch t.st.State {
	case "connecting", "code", "password", "downloading":
		return true
	}
	return false
}

// Start begins (or repeats) an import. Empty fields reuse the saved ones.
func (t *TGImport) Start(apiID, apiHash, phone string) error {
	if t.busy() {
		return fmt.Errorf("an import is already running")
	}
	c := t.config()
	if s := strings.TrimSpace(apiID); s != "" {
		id, err := strconv.Atoi(s)
		if err != nil || id <= 0 {
			return fmt.Errorf("the API ID is a number, like 1234567")
		}
		c.APIID = id
	}
	if s := strings.TrimSpace(apiHash); s != "" {
		if len(s) != 32 {
			return fmt.Errorf("the API hash is 32 letters and numbers. Copy it again from my.telegram.org")
		}
		c.APIHash = s
	}
	if s := strings.TrimSpace(phone); s != "" {
		s = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(s)
		if !strings.HasPrefix(s, "+") {
			return fmt.Errorf("start the phone number with + and your country code, like +1 555 123 4567")
		}
		c.Phone = s
	}
	if c.APIID == 0 || c.APIHash == "" {
		return fmt.Errorf("fill in your API ID and API hash first")
	}
	if c.Phone == "" && !t.Status().LoggedIn {
		return fmt.Errorf("fill in your phone number")
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(t.configPath(), b, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.mu.Lock()
	t.cancel = cancel
	t.code = make(chan string, 1)
	t.pass = make(chan string, 1)
	t.st = TGStatus{State: "connecting", Message: "Connecting to Telegram…"}
	t.mu.Unlock()
	t.app.Emit("tg", t.Status())
	go t.run(ctx, c)
	return nil
}

func (t *TGImport) Code(code string) {
	select {
	case t.code <- strings.TrimSpace(code):
	default:
	}
}

func (t *TGImport) Password(p string) {
	select {
	case t.pass <- p:
	default:
	}
}

func (t *TGImport) Cancel() {
	t.mu.Lock()
	c := t.cancel
	t.mu.Unlock()
	if c != nil {
		c()
	}
}

// Logout forgets the saved Telegram login (and the API ID/hash).
func (t *TGImport) Logout() error {
	if t.busy() {
		return fmt.Errorf("wait for the import to finish")
	}
	os.Remove(t.sessionPath())
	os.Remove(t.configPath())
	t.update(func(s *TGStatus) { *s = TGStatus{State: "idle"} })
	return nil
}

// tgAuth answers Telegram's login questions with what the user types in the UI.
type tgAuth struct {
	t     *TGImport
	phone string
}

func (a tgAuth) Phone(context.Context) (string, error) {
	if a.phone == "" {
		return "", fmt.Errorf("your Telegram login expired. Fill in your phone number and connect again")
	}
	return a.phone, nil
}

func (a tgAuth) Code(ctx context.Context, _ *tg.AuthSentCode) (string, error) {
	a.t.update(func(s *TGStatus) {
		s.State, s.Message = "code", "Telegram sent you a login code in the Telegram app. Type it here."
	})
	select {
	case c := <-a.t.code:
		a.t.update(func(s *TGStatus) { s.State, s.Message = "connecting", "Checking the code…" })
		return c, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a tgAuth) Password(ctx context.Context) (string, error) {
	a.t.update(func(s *TGStatus) {
		s.State, s.Message = "password", "Your account has two-step verification. Type your Telegram cloud password."
	})
	select {
	case p := <-a.t.pass:
		a.t.update(func(s *TGStatus) { s.State, s.Message = "connecting", "Checking the password…" })
		return p, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (a tgAuth) AcceptTermsOfService(context.Context, tg.HelpTermsOfService) error {
	return fmt.Errorf("open the Telegram app once and accept its terms, then try again")
}

func (a tgAuth) SignUp(context.Context) (auth.UserInfo, error) {
	return auth.UserInfo{}, fmt.Errorf("that number has no Telegram account")
}

func friendlyTGErr(err error) string {
	s := err.Error()
	switch {
	case errors.Is(err, context.Canceled):
		return "Stopped."
	case strings.Contains(s, "PHONE_CODE_INVALID"):
		return "That code wasn't right. Connect again to get a new one."
	case strings.Contains(s, "PHONE_CODE_EXPIRED"):
		return "That code expired. Connect again to get a new one."
	case strings.Contains(s, "PASSWORD_HASH_INVALID"):
		return "That password wasn't right. Connect again to retry."
	case strings.Contains(s, "API_ID_INVALID"), strings.Contains(s, "API_ID_PUBLISHED_FLOOD"):
		return "Telegram didn't accept that API ID / hash. Copy both again from my.telegram.org."
	case strings.Contains(s, "PHONE_NUMBER_INVALID"):
		return "Telegram didn't recognise that phone number. Include + and your country code."
	case strings.Contains(s, "FLOOD_WAIT"):
		return "Telegram asked us to slow down. Wait a few minutes and try again."
	case strings.Contains(s, "AUTH_KEY_UNREGISTERED"), strings.Contains(s, "SESSION_REVOKED"):
		return "Your Telegram login was ended from another device. Connect again."
	}
	return s
}

func (t *TGImport) run(ctx context.Context, c tgConfig) {
	client := telegram.NewClient(c.APIID, c.APIHash, telegram.Options{
		SessionStorage: &session.FileStorage{Path: t.sessionPath()},
		Device:         telegram.DeviceConfig{DeviceModel: "GifHound", AppVersion: appVersion, SystemVersion: "Windows"},
	})
	err := client.Run(ctx, func(ctx context.Context) error {
		flow := auth.NewFlow(tgAuth{t: t, phone: c.Phone}, auth.SendCodeOptions{})
		if err := client.Auth().IfNecessary(ctx, flow); err != nil {
			return err
		}
		t.update(func(s *TGStatus) { s.State, s.Message = "downloading", "Getting your saved GIFs…" })
		api := client.API()
		res, err := api.MessagesGetSavedGifs(ctx, 0)
		if err != nil {
			return err
		}
		saved, ok := res.(*tg.MessagesSavedGifs)
		if !ok {
			return fmt.Errorf("Telegram returned no saved GIFs")
		}
		docs := []*tg.Document{}
		for _, d := range saved.Gifs {
			if doc, ok := d.AsNotEmpty(); ok {
				docs = append(docs, doc)
			}
		}
		t.update(func(s *TGStatus) { s.Total, s.Message = len(docs), fmt.Sprintf("Copying %d saved GIFs…", len(docs)) })
		dl := downloader.NewDownloader()
		for _, doc := range docs {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			key := fmt.Sprintf("tg://document/%d", doc.ID)
			if id := t.app.Store.ByURL(key); id != 0 {
				t.update(func(s *TGStatus) { s.Done++; s.Dup++ })
				continue
			}
			tags := []string{"telegram"}
			for _, at := range doc.GetAttributes() {
				if fn, ok := at.(*tg.DocumentAttributeFilename); ok {
					tags = append(tags, slugTags(strings.TrimSuffix(fn.FileName, filepath.Ext(fn.FileName)))...)
				}
			}
			tmp, err := os.CreateTemp(t.app.TmpDir, "tg-*")
			if err != nil {
				return err
			}
			_, derr := dl.Download(api, doc.AsInputDocumentFileLocation("")).Stream(ctx, tmp)
			tmp.Seek(0, 0)
			var g *Gif
			dup := false
			if derr == nil {
				g, dup, derr = t.app.saveStream(tmp, Gif{Source: "telegram", URL: key}, tags)
			}
			tmp.Close()
			os.Remove(tmp.Name())
			if derr != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				t.update(func(s *TGStatus) { s.Done++; s.Failed++ })
				continue
			}
			t.app.Store.AddURLs(g.ID, key)
			t.update(func(s *TGStatus) {
				s.Done++
				if dup {
					s.Dup++
				} else {
					s.Saved++
				}
			})
			t.app.Emit("library", nil)
		}
		return nil
	})
	t.update(func(s *TGStatus) {
		if err != nil {
			s.State, s.Message = "error", friendlyTGErr(err)
			return
		}
		s.State = "done"
		s.Message = fmt.Sprintf("Done: %d new GIFs saved, %d you already had.", s.Saved, s.Dup)
		if s.Failed > 0 {
			s.Message += fmt.Sprintf(" %d couldn't be downloaded.", s.Failed)
		}
	})
	t.app.Emit("library", nil)
}
