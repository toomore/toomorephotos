package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/toomore/toomorephotos/db"
)

func day(s string) *time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func ids(ts []tile) string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return strings.Join(out, " ")
}

func TestCatalogOrderAndNeighbors(t *testing.T) {
	c := newCatalog([]db.CatalogRow{
		{ID: "10", Posted: 5}, {ID: "9", Posted: 5}, {ID: "7", Posted: 9}, {ID: "8", Posted: 1},
	})
	// 同一批上傳的時間相同，要照 id 的數值而不是字串排
	var all []tile
	for _, p := range c.photos {
		all = append(all, p.tile)
	}
	if got := ids(all); got != "8 9 10 7" {
		t.Fatalf("order = %s, want 8 9 10 7", got)
	}
	prev, next := c.Neighbors("9")
	if prev == nil || next == nil || prev.ID != "8" || next.ID != "10" {
		t.Errorf("Neighbors(9) = %v %v", prev, next)
	}
	if prev, _ := c.Neighbors("8"); prev != nil {
		t.Errorf("第一張不該有上一張: %v", prev)
	}
	if prev, next := c.Neighbors("404"); prev != nil || next != nil {
		t.Error("不存在的照片不該有前後張")
	}
}

func TestCatalogTagged(t *testing.T) {
	c := newCatalog([]db.CatalogRow{
		{ID: "1", Posted: 1, Tags: []string{"AGFA", "Japan"}},
		{ID: "2", Posted: 2, Tags: []string{"agfa"}},
		{ID: "3", Posted: 3, Tags: []string{"AGFA", "japan", "JAPAN"}},
	})
	for q, want := range map[string]string{"agfa": "3 2 1", "Japan": "3 1", "agfa,japan": "3 1", "nope": "", "": "", ",": ""} {
		if got := ids(c.Tagged(q)); got != want {
			t.Errorf("Tagged(%q) = %q, want %q", q, got, want)
		}
	}
	if got := c.tagLabel("agfa,double_exposure"); got != "AGFA × double exposure" {
		t.Errorf("tagLabel = %q", got)
	}
}

func TestCatalogRelatedPrefersSubjectOverGear(t *testing.T) {
	rows := []db.CatalogRow{
		{ID: "1", Tags: []string{"japan", "cat", "FM2"}},
		{ID: "2", Tags: []string{"taiwan", "cat"}},
		{ID: "3", Tags: []string{"japan", "FM2"}},
	}
	for i := 10; i < 60; i++ {
		rows = append(rows, db.CatalogRow{ID: fmt.Sprint(i), Tags: []string{"japan"}})
	}
	got := newCatalog(rows).Related("1")
	if len(got) != relatedCount || got[0].ID != "2" {
		t.Errorf("Related = %s, want 2 first and %d photos", ids(got), relatedCount)
	}
	for _, p := range got {
		if p.ID == "1" {
			t.Error("相關作品不該包含自己")
		}
	}
}

func TestCatalogRelatedLimitsSameDay(t *testing.T) {
	var rows []db.CatalogRow
	for i := range 30 {
		r := db.CatalogRow{ID: fmt.Sprint(100 + i), Tags: []string{"x"}, Taken: day("2015-09-02")}
		if i >= 15 {
			r.Taken = day("2016-01-01")
		}
		rows = append(rows, r)
	}
	rows = append(rows, db.CatalogRow{ID: "1", Tags: []string{"y"}})
	c := newCatalog(rows)
	n := 0
	for _, p := range c.Related("100") {
		if c.byID[p.ID].Taken.Equal(*day("2015-09-02")) {
			n++
		}
	}
	if n != relatedSameDay {
		t.Errorf("同一天的照片有 %d 張, want %d", n, relatedSameDay)
	}
}

// newCatalogApp serves n photos tagged "Tokyo Night" from an in-memory catalog.
func newCatalogApp(t *testing.T, n int) (*App, http.Handler) {
	t.Helper()
	a := newTestApp(t, []string{"tokyo night"})
	var rows []db.CatalogRow
	for i := range n {
		rows = append(rows, db.CatalogRow{ID: fmt.Sprint(1000 + i), Title: "t", Posted: int64(i), Width: 3, Height: 2, Tags: []string{"Tokyo Night"}})
	}
	a.cat.Store(newCatalog(rows))
	mux := http.NewServeMux()
	mux.HandleFunc("/t/{$}", a.tagIndexPage)
	mux.HandleFunc("/t/{tag}", a.tag)
	mux.HandleFunc("/p/", a.photo)
	mux.HandleFunc("/", a.index)
	return a, mux
}

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func TestTagPages(t *testing.T) {
	_, h := newCatalogApp(t, 150)
	for path, want := range map[string]int{
		"/t/":                      200,
		"/t/tokyo%20night":         200,
		"/t/Tokyo%20Night?page=2":  200,
		"/t/tokyo%20night?page=3":  404,
		"/t/tokyo%20night?page=0":  404,
		"/t/tokyo%20night?page=-1": 404,
		"/t/tokyo%20night?page=x":  404,
		"/t/nope":                  404,
	} {
		if w := get(h, path); w.Code != want {
			t.Errorf("GET %s = %d, want %d", path, w.Code, want)
		}
	}
	if n := strings.Count(get(h, "/t/tokyo%20night?page=2").Body.String(), `<img loading="lazy"`); n != 50 {
		t.Errorf("第 2 頁有 %d 張, want 50", n)
	}
	if body := get(h, "/").Body.String(); !strings.Contains(body, `href="/t/tokyo%20night"`) {
		t.Error("首頁沒有連到目前主題")
	}
}

// Without a catalog a made-up tag must not turn into a Flickr search.
func TestTagPageWithoutCatalog(t *testing.T) {
	a := newTestApp(t, []string{"a"}) // a.Flickr is nil: any API call panics
	mux := http.NewServeMux()
	mux.HandleFunc("/t/{tag}", a.tag)
	if w := get(mux, "/t/whatever"); w.Code != 404 {
		t.Errorf("status = %d, want 404", w.Code)
	}
}

func TestPhotoPageETagFollowsNeighbors(t *testing.T) {
	a, h := newCatalogApp(t, 3)
	add := func(posted int64) {
		rows := []db.CatalogRow{{ID: testPhotoID, Posted: 10}, {ID: "5", Posted: posted}}
		a.cat.Store(newCatalog(rows))
	}
	add(9)
	before := get(h, "/p/"+testPhotoID)
	if !strings.Contains(before.Body.String(), `rel="prev" href="/p/5-"`) {
		t.Error("照片頁沒有上一張的連結")
	}
	add(11)
	if after := get(h, "/p/"+testPhotoID); after.Header().Get("ETag") == before.Header().Get("ETag") {
		t.Error("前後張變了但 ETag 沒變，快取會留住舊連結")
	}
}
