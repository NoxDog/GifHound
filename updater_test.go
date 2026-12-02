package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{{"v0.4.0", "0.3.2", true}, {"v0.3.2", "0.3.2", false}, {"v0.3.10", "0.3.9", true}, {"v1.0.0", "0.9.9", true}, {"v0.3.1", "0.3.2", false}}
	for _, c := range cases {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestDownloadUpdate(t *testing.T) {
	exe := []byte("MZ pretend new GifHound")
	sum := sha256.Sum256(exe)
	good := hex.EncodeToString(sum[:])
	sums := good
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name":"v99.0.0","body":"notes","html_url":"x","assets":[{"name":"GifHound.exe","browser_download_url":"%[1]s/exe","size":%[2]d},{"name":"SHA256SUMS.txt","browser_download_url":"%[1]s/sums"}]}`, srv.URL, len(exe))
		case "/exe":
			w.Write(exe)
		case "/sums":
			fmt.Fprintf(w, "%s  GifHound.exe\n", sums)
		}
	}))
	defer srv.Close()
	old := updateAPI
	updateAPI = srv.URL + "/latest"
	defer func() { updateAPI = old }()

	a := newTestApp(t)
	info, err := a.CheckUpdate()
	if err != nil || !info.Newer || info.Latest != "99.0.0" || info.Notes != "notes" {
		t.Fatalf("check: %+v %v", info, err)
	}
	p, _, err := a.DownloadUpdate(func(int64, int64) {})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(exe) {
		t.Fatal("downloaded file differs")
	}
	sums = strings.Repeat("0", 64)
	if _, _, err := a.DownloadUpdate(func(int64, int64) {}); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("bad checksum accepted: %v", err)
	}
}
