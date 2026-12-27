package main

import (
	"bytes"
	"context"
	"html/template"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/toomore/toomorephotos/cache"
	"github.com/toomore/toomorephotos/flickr"
)

const (
	testUserID  = "92438116@N00"
	testPhotoID = "22948409279"
)

// newTestApp builds an App whose cache already holds everything the handlers
// read, so no request reaches Flickr (App.API is nil) or PostgreSQL.
func newTestApp(t *testing.T, tags []string) *App {
	t.Helper()
	funcs := newTemplateFuncs(nil)
	tplIndex := template.Must(parsePage(funcs, "./index.htm"))
	tplPhoto := template.Must(parsePage(funcs, "./photo.htm"))

	a := &App{
		Tags:          tags,
		UserID:        testUserID,
		TplIndex:      tplIndex,
		TplPhoto:      tplPhoto,
		TplList:       template.Must(parsePage(funcs, "./list.htm")),
		TplCards:      template.Must(parsePage(funcs, "./cards.htm")),
		TplPicks:      template.Must(parsePage(funcs, "./picks.htm")),
		PhotoPageExpr: regexp.MustCompile(`/p/([0-9]+)-?(.+)?`),
		Cache:         cache.NewMemoryCache(),
	}

	photo := flickr.Photo{ID: testPhotoID, Title: "test", Secret: "05565b8464", Server: "5662", Farm: 6, Ispublic: 1}
	var info flickr.PhotosGetInfo
	info.Common.Stat = "ok"
	info.Photo.ID = testPhotoID
	info.Photo.Secret = photo.Secret
	info.Photo.Server = photo.Server
	info.Photo.Farm = photo.Farm
	info.Photo.Owner.Nsid = testUserID
	info.Photo.Title.Content = "test"

	ctx := context.Background()
	for _, tag := range tags {
		a.Cache.Set(ctx, "index:"+tag, []flickr.Photo{photo}, time.Hour)
	}
	a.Cache.Set(ctx, "sitemap", []flickr.Photo{photo}, time.Hour)
	a.Cache.Set(ctx, "photo:"+testPhotoID, info, time.Hour)
	a.Cache.Set(ctx, "photosizes:"+testPhotoID, photoSizesVal{Width: 1024, Height: 683}, time.Hour)
	a.Cache.Set(ctx, "related:"+testPhotoID, []flickr.Photo{}, time.Hour)
	return a
}

func TestIndexTagQuery(t *testing.T) {
	a := newTestApp(t, []string{"a", "b", "c"})
	for _, tt := range []struct {
		query string
		want  string
	}{
		{"?t=0", "a"},
		{"?t=2", "c"},
		{"?t=4", "b"},
		{"?t=-1", "c"},
		{"?t=-7", "c"},
		{"?t=-3", "a"},
	} {
		t.Run(tt.query, func(t *testing.T) {
			w := httptest.NewRecorder()
			a.index(w, httptest.NewRequest("GET", "/"+tt.query, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", w.Code)
			}
			if got := w.Header().Get("X-Tags"); got != tt.want {
				t.Errorf("X-Tags = %q, want %q", got, tt.want)
			}
		})
	}
}

// "/" catches every path no other route claims; those must not look like pages.
func TestIndexUnknownPathIs404(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	for path, want := range map[string]int{
		"/":              http.StatusOK,
		"/?t=0":          http.StatusOK,
		"/nope":          http.StatusNotFound,
		"/ads.txt":       http.StatusNotFound,
		"/f/x/1/2.jpg":   http.StatusNotFound,
		"/index.php?t=0": http.StatusNotFound,
	} {
		w := httptest.NewRecorder()
		a.index(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Errorf("GET %s = %d, want %d", path, w.Code, want)
		}
		if want == http.StatusNotFound && w.Header().Get("ETag") != "" {
			t.Errorf("GET %s: a 404 must not carry the homepage ETag", path)
		}
	}
}

func TestPhotoCacheControl(t *testing.T) {
	a := newTestApp(t, []string{"a"})

	w := httptest.NewRecorder()
	a.photo(w, httptest.NewRequest("GET", "/p/"+testPhotoID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if w.Header().Get("Cache-Control") == "" {
		t.Error("200 response has no Cache-Control, so nginx proxy_cache never stores /p/")
	}

	r := httptest.NewRequest("GET", "/p/"+testPhotoID, nil)
	r.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w = httptest.NewRecorder()
	a.photo(w, r)
	if w.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304", w.Code)
	}
	if w.Header().Get("Cache-Control") == "" {
		t.Error("304 response has no Cache-Control")
	}
}

func TestLogsClientIP(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)

	r := httptest.NewRequest("GET", "/p/"+testPhotoID, nil)
	r.Header.Set("X-Real-Ip", "172.71.8.38")        // nginx sets this to the Cloudflare edge
	r.Header.Set("CF-Connecting-IP", "203.0.113.9") // the actual visitor
	logs(r, "")

	if out := buf.String(); !strings.Contains(out, " 203.0.113.9 GET ") {
		t.Errorf("log line does not start with the visitor IP: %q", out)
	}
}

func makePhotos(n int) []flickr.Photo {
	photos := make([]flickr.Photo, n)
	for i := range photos {
		photos[i] = flickr.Photo{ID: strconv.Itoa(1000000 + i), Title: "t", Secret: "s", Server: "1", Farm: 6, Ispublic: 1}
	}
	return photos
}

func TestDailyPick(t *testing.T) {
	photos := makePhotos(2801)

	got := dailyPick(photos, "japan", 260, indexPhotoCount)
	if len(got) != indexPhotoCount {
		t.Fatalf("挑出 %d 張, want %d", len(got), indexPhotoCount)
	}

	// 同一天同一個 tag 必須完全一致，否則 ETag 與 Cloudflare 的快取會說謊
	again := dailyPick(photos, "japan", 260, indexPhotoCount)
	for i := range got {
		if got[i].ID != again[i].ID {
			t.Fatalf("同樣的輸入挑出不同結果，第 %d 張 %s != %s", i, got[i].ID, again[i].ID)
		}
	}

	seen := make(map[string]bool, len(got))
	for _, p := range got {
		if seen[p.ID] {
			t.Errorf("同一張照片重複出現: %s", p.ID)
		}
		seen[p.ID] = true
	}

	// 換一天要換一批
	tomorrow := dailyPick(photos, "japan", 261, indexPhotoCount)
	same := 0
	for i := range got {
		if got[i].ID == tomorrow[i].ID {
			same++
		}
	}
	if same == len(got) {
		t.Error("換一天挑出的照片完全相同")
	}

	// 換一個 tag 也要不一樣
	other := dailyPick(photos, "taiwan", 260, indexPhotoCount)
	if other[0].ID == got[0].ID && other[1].ID == got[1].ID {
		t.Error("不同 tag 挑出相同起點")
	}
}

func TestDailyPickSmallAndEmptyInput(t *testing.T) {
	for _, n := range []int{0, 1, 30, indexPhotoCount} {
		photos := makePhotos(n)
		got := dailyPick(photos, "japan", 260, indexPhotoCount)
		if len(got) != n {
			t.Errorf("總共 %d 張時挑出 %d 張, want %d", n, len(got), n)
		}
	}
}

func TestIndexLimitsWallAndPrefetch(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	a.Cache.Set(context.Background(), "index:a", makePhotos(500), time.Hour)

	w := httptest.NewRecorder()
	a.index(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := w.Body.String()

	if n := strings.Count(body, `<img loading="lazy"`); n != indexPhotoCount {
		t.Errorf("照片牆有 %d 張, want %d", n, indexPhotoCount)
	}
	if n := strings.Count(body, `rel="prefetch"`); n != indexPrefetchCount {
		t.Errorf("prefetch 有 %d 個, want %d", n, indexPrefetchCount)
	}
}

// The 404 must be a real HTML page (WCAG 2.4.2 title, 3.1.1 lang) with a way home.
func TestNotFoundIsAccessibleHTML(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	rec := httptest.NewRecorder()
	a.photo(rec, httptest.NewRequest("GET", "/p/notanumber", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{`<html lang="zh-Hant">`, "<title>", `<a href="/">`} {
		if !strings.Contains(body, want) {
			t.Errorf("404 body missing %q", want)
		}
	}
}

// Photo page keeps a single h1 (the photo title) and a short alt on the main image.
func TestPhotoPageHeadingAndAlt(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	rec := httptest.NewRecorder()
	a.photo(rec, httptest.NewRequest("GET", "/p/"+testPhotoID+"-test", nil))
	body := rec.Body.String()
	if n := strings.Count(body, "<h1"); n != 1 {
		t.Errorf("h1 count = %d, want 1", n)
	}
	if !strings.Contains(body, `alt="test Photo by Toomore"`) {
		t.Errorf("main image alt should be title only")
	}
	if !strings.Contains(body, `<main>`) {
		t.Errorf("photo page missing main landmark")
	}
}

// An untitled photo must not render an empty h1, and its alt falls back to the description.
func TestPhotoPageUntitled(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	var info flickr.PhotosGetInfo
	info.Common.Stat = "ok"
	info.Photo.ID = testPhotoID
	info.Photo.Owner.Nsid = testUserID
	info.Photo.Description.Content = "南千住街道"
	a.Cache.Set(context.Background(), "photo:"+testPhotoID, info, time.Hour)
	rec := httptest.NewRecorder()
	a.photo(rec, httptest.NewRequest("GET", "/p/"+testPhotoID, nil))
	body := rec.Body.String()
	if strings.Contains(body, "<h1") {
		t.Errorf("untitled photo should not render an h1")
	}
	if !strings.Contains(body, `alt="南千住街道 Photo by Toomore"`) {
		t.Errorf("untitled photo alt should fall back to description")
	}
}
