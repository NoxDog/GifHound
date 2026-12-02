package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/gif"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type nopPlat struct{ copied []string }

func (n *nopPlat) CopyFiles(p []string) error { n.copied = p; return nil }
func (n *nopPlat) PasteToPrevious() error     { return nil }
func (n *nopPlat) BackToPrevious()            {}
func (n *nopPlat) StartDrag(string) error     { return nil }
func (n *nopPlat) Reveal(string)              {}
func (n *nopPlat) OpenURL(string)             {}
func (n *nopPlat) ApplyUpdate(string) error   { return nil }

func tinyGif(c uint8) []byte {
	img := image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.Black, color.Gray{c}})
	img.Set(1, 1, color.Gray{c})
	var b bytes.Buffer
	gif.EncodeAll(&b, &gif.GIF{Image: []*image.Paletted{img}, Delay: []int{5}})
	return b.Bytes()
}

func newTestApp(t *testing.T) *App {
	a, err := NewApp(t.TempDir(), &nopPlat{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Store.Close() })
	return a
}

func TestSlugTags(t *testing.T) {
	got := strings.Join(slugTags("cat-dance-happy-gif-27392844"), ",")
	if got != "cat,dance,happy" {
		t.Fatalf("got %q", got)
	}
}

func TestResolve(t *testing.T) {
	r, _ := resolve("https://tenor.com/view/cat-vibing-gif-18276455")
	if r.media != "" || r.page == "" || strings.Join(r.tags, ",") != "cat,vibing" {
		t.Fatalf("tenor: %+v", r)
	}
	r, _ = resolve("https://giphy.com/gifs/funny-dog-l0HlBO7eyXzSZkJri")
	if r.media != "https://media.giphy.com/media/l0HlBO7eyXzSZkJri/giphy.gif" || strings.Join(r.tags, ",") != "funny,dog" {
		t.Fatalf("giphy: %+v", r)
	}
	r, _ = resolve("https://media.giphy.com/media/l0HlBO7eyXzSZkJri/giphy.webp")
	if r.media != "https://media.giphy.com/media/l0HlBO7eyXzSZkJri/giphy.gif" {
		t.Fatalf("giphy media: %+v", r)
	}
	if _, err := resolve("hello"); err == nil {
		t.Fatal("want error")
	}
}

func TestPageMedia(t *testing.T) {
	page := `<html><head><meta property="og:title" content="Cat Vibing GIF - Cat Vibing - Discover &amp; Share GIFs">
	<meta property="og:video" content="https://media.tenor.com/x/cat.mp4"><meta property="og:image" content="https://media.tenor.com/y/cat.gif"></head>`
	m, title := pageMedia([]byte(page))
	if m != "https://media.tenor.com/y/cat.gif" || !strings.HasPrefix(title, "Cat Vibing") {
		t.Fatalf("%q %q", m, title)
	}
}

func TestSaveLinkAndDedup(t *testing.T) {
	a := newTestApp(t)
	g1 := tinyGif(200)
	mux := http.NewServeMux()
	mux.HandleFunc("/a/party-parrot.gif", func(w http.ResponseWriter, r *http.Request) { w.Write(g1) })
	mux.HandleFunc("/b/same.gif", func(w http.ResponseWriter, r *http.Request) { w.Write(g1) })
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<meta property="og:image" content="http://` + r.Host + `/a/party-parrot.gif"><meta property="og:title" content="Party Parrot GIF">`))
	})
	mux.HandleFunc("/dead.gif", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("/text.gif", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("hello")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	g, dup, err := a.SaveLink(srv.URL+"/a/party-parrot.gif", "", []string{"Birds"})
	if err != nil || dup {
		t.Fatal(err, dup)
	}
	if g.Ext != "gif" || g.Width != 4 || strings.Join(g.Tags, ",") != "birds,parrot,party" {
		t.Fatalf("%+v", g)
	}
	if _, err := os.Stat(a.Store.Path(g)); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(a.Store.Path(g), a.Root) {
		t.Fatal("file outside app folder")
	}
	// same link again → dup, same bytes from another link → dup by hash
	if g2, dup, _ := a.SaveLink(srv.URL+"/a/party-parrot.gif", "", nil); !dup || g2.ID != g.ID {
		t.Fatal("expected link dup")
	}
	if g2, dup, _ := a.SaveLink(srv.URL+"/b/same.gif", "", []string{"same"}); !dup || g2.ID != g.ID {
		t.Fatal("expected hash dup")
	}
	if g3, dup, err := a.SaveLink(srv.URL+"/page", "", nil); err != nil || !dup || g3.ID != g.ID {
		t.Fatal("page should resolve to the same gif", err, dup)
	}
	if _, _, err := a.SaveLink(srv.URL+"/dead.gif", "", nil); err == nil || !strings.Contains(err.Error(), "dead") {
		t.Fatal("want dead link error, got", err)
	}
	if _, _, err := a.SaveLink(srv.URL+"/text.gif", "", nil); err != errNotMedia {
		t.Fatal("want not media, got", err)
	}
	all, _ := a.Store.All()
	if len(all) != 1 {
		t.Fatalf("want 1 gif, got %d", len(all))
	}
	if !strings.Contains(strings.Join(all[0].Tags, ","), "same") {
		t.Fatal("dup tags not merged", all[0].Tags)
	}
	// temp files stay inside the app folder and are cleaned up
	if ents, _ := os.ReadDir(a.TmpDir); len(ents) != 0 {
		t.Fatal("temp left behind", ents)
	}
}

func TestSearch(t *testing.T) {
	gs := []*Gif{
		{ID: 1, Tags: []string{"cat", "dance"}, Added: 1},
		{ID: 2, Tags: []string{"catgirl", "wave"}, Added: 2, Uses: 5},
		{ID: 3, Tags: []string{"thumbs up"}, Title: "Nice one", Added: 3},
		{ID: 4, Added: 4, Ext: "mp4"},
	}
	ids := func(r []*Gif) string {
		var s []string
		for _, g := range r {
			s = append(s, string(rune('0'+g.ID)))
		}
		return strings.Join(s, "")
	}
	if got := ids(Search(gs, "cat", "")); got != "12" {
		t.Fatal("cat:", got)
	}
	if got := ids(Search(gs, "cat -dance", "")); got != "2" {
		t.Fatal("cat -dance:", got)
	}
	if got := ids(Search(gs, `"thumbs up"`, "")); got != "3" {
		t.Fatal("quoted:", got)
	}
	if got := ids(Search(gs, "up", "")); got != "3" {
		t.Fatal("word in tag:", got)
	}
	if got := ids(Search(gs, "nice", "")); got != "3" {
		t.Fatal("title:", got)
	}
	if got := ids(Search(gs, "is:untagged", "")); got != "4" {
		t.Fatal("untagged:", got)
	}
	if got := ids(Search(gs, "", "used")); got != "2431" {
		t.Fatal("used sort:", got)
	}
}

func TestImportScan(t *testing.T) {
	fav := "\x0a\x40https://media.tenor.com/abc/cat-jam.gif\x12\x05hello https://cdn.discordapp.com/attachments/1/2/dance.mp4?ex=1&is=2"
	settings := `{"settings":{"frecency":"` + base64.StdEncoding.EncodeToString([]byte(fav+strings.Repeat("x", 200))) + `"}}`
	msgs := "ID,Timestamp,Contents\n1,2024,lol https://tenor.com/view/lol-laugh-gif-123 and https://example.com/page\n2,2024,https://tenor.com/view/lol-laugh-gif-123\n"
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	w, _ := zw.Create("Account/user.json")
	w.Write([]byte(settings))
	w, _ = zw.Create("Messages/c123/messages.csv")
	w.Write([]byte(msgs))
	zw.Close()
	found, err := ScanZip(bytes.NewReader(b.Bytes()), int64(b.Len()), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range found {
		got[f.URL] = f.Group
	}
	if got["https://media.tenor.com/abc/cat-jam.gif"] != "favorites" || got["https://tenor.com/view/lol-laugh-gif-123"] != "messages" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["https://example.com/page"]; ok {
		t.Fatal("non-gif link included")
	}
	if len(found) != 3 {
		t.Fatalf("want 3, got %d: %v", len(found), got)
	}
}

func TestTagsMergeDelete(t *testing.T) {
	a := newTestApp(t)
	g1, _, err := a.saveStream(bytes.NewReader(tinyGif(100)), Gif{Source: "file"}, []string{"Cat", " cat ", "#Happy"})
	if err != nil {
		t.Fatal(err)
	}
	g2, _, _ := a.saveStream(bytes.NewReader(tinyGif(150)), Gif{Source: "file"}, []string{"cat", "dance"})
	g1, _ = a.Store.Get(g1.ID)
	if strings.Join(g1.Tags, ",") != "cat,happy" {
		t.Fatal(g1.Tags)
	}
	a.Store.SetMeta(g1.ID, 0, 0, "ff00ff00ff00ff00")
	a.Store.SetMeta(g2.ID, 0, 0, "ff00ff00ff00ff01")
	d, _ := a.Store.Dupes(6)
	if len(d) != 1 {
		t.Fatal("want 1 dupe pair", d)
	}
	if err := a.Store.Merge(g1.ID, g2.ID); err != nil {
		t.Fatal(err)
	}
	g1, _ = a.Store.Get(g1.ID)
	if strings.Join(g1.Tags, ",") != "cat,dance,happy" {
		t.Fatal(g1.Tags)
	}
	if _, err := os.Stat(filepath.Join(a.DataDir, "deleted", g2.File)); err != nil {
		t.Fatal("deleted file should be kept in data/deleted")
	}
	a.Store.RenameTag("happy", "joy")
	tags, _ := a.Store.Tags()
	if len(tags) != 3 || Suggest(tags, "jo", 5)[0].Tag != "joy" {
		t.Fatal(tags)
	}
	// send prepares a nicely named copy inside the app folder
	g1, _ = a.Store.Get(g1.ID)
	p, _, err := a.PrepareSend(g1, false)
	if err != nil || !strings.HasPrefix(p, a.Root) || filepath.Base(p) != "cat-dance-joy.gif" {
		t.Fatal(p, err)
	}
}

func TestToGif(t *testing.T) {
	a := newTestApp(t)
	ff := a.ffmpegPath()
	if ff == "" {
		t.Skip("no ffmpeg")
	}
	src := filepath.Join(a.TmpDir, "in.mp4")
	if out, err := runCmd(ff, "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=30:duration=2", "-pix_fmt", "yuv420p", src); err != nil {
		t.Fatal(string(out))
	}
	dst := filepath.Join(a.TmpDir, "out.gif")
	if err := a.toGif(ff, src, dst, 400*1024, 640); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(dst)
	if mediaKind(b) != "gif" || len(b) > 400*1024 {
		t.Fatalf("bad gif, %d bytes", len(b))
	}
}

func runCmd(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

func TestSuggestFavLinksBackup(t *testing.T) {
	a := newTestApp(t)
	gb := tinyGif(90)
	mux := http.NewServeMux()
	mux.HandleFunc("/view/happy-dance-party-gif-123", func(w http.ResponseWriter, r *http.Request) { w.Write(gb) })
	srv := httptest.NewServer(mux)
	g, _, err := a.SaveLink(srv.URL+"/view/happy-dance-party-gif-123", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	a.Store.SetTags(g.ID, []string{"happy"})
	g, _ = a.Store.Get(g.ID)
	sug := SuggestFor(g, []TagCount{{"party", 3}, {"cat", 2}})
	if strings.Join(sug, ",") != "dance,party" {
		t.Fatal("suggest:", sug)
	}
	// favourites
	a.Store.SetFav(g.ID, true)
	all, _ := a.Store.All()
	if len(Search(all, "is:fav", "")) != 1 {
		t.Fatal("fav filter")
	}
	// dead-link checker: alive, then the server goes away
	a.CheckLinks()
	waitLinks(a)
	if st := a.LinkStats(); st.OK != 1 || st.Dead != 0 {
		t.Fatalf("want alive: %+v", st)
	}
	mux2 := http.NewServeMux()
	srv.Config.Handler = mux2 // now everything 404s
	a.CheckLinks()
	waitLinks(a)
	if st := a.LinkStats(); st.Dead != 1 {
		t.Fatalf("want dead: %+v", st)
	}
	srv.Close()
	// backup
	p, err := a.Backup(func(int, int) {})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(p)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	zr.Close()
	if !names["data/gifhound.db"] || !names["library/"+g.File] || !names["RESTORE.txt"] {
		t.Fatal("backup contents:", names)
	}
}

func waitLinks(a *App) {
	for i := 0; i < 200 && a.links.running.Load(); i++ {
		time.Sleep(20 * time.Millisecond)
	}
}
