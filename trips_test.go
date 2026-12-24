package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/toomore/toomorephotos/db"
)

// shots makes n photos on one day in one region.
func shots(first, n int, date, country, region string) []db.CatalogRow {
	var out []db.CatalogRow
	for i := range n {
		out = append(out, db.CatalogRow{ID: strconv.Itoa(first + i), Posted: int64(first + i), Taken: day(date), Country: country, Region: region})
	}
	return out
}

func TestBuildTrips(t *testing.T) {
	c := newCatalog(slices.Concat(
		shots(100, 5, "2015-09-02", "日本", "福岡県"),
		shots(200, 6, "2015-09-04", "日本", "熊本県"),
		shots(300, 2, "2015-09-05", "日本", "福岡県"), // 折返，仍是同一趟
		shots(400, 1, "2015-09-05", "", ""),      // 沒座標，跟著當天多數
		shots(500, 5, "2015-11-01", "日本", "福岡県"), // 隔很久，另一趟
		shots(600, 4, "2016-01-01", "日本", "長崎県"), // 張數不足
		[]db.CatalogRow{{ID: "700", Country: "日本", Region: "福岡県"}},
	))
	var got []string
	for _, tr := range c.trips {
		got = append(got, tr.Slug+":"+strconv.Itoa(tr.Count()))
	}
	want := "2015-11-01-福岡県:5 2015-09-04-熊本県:6 2015-09-02-福岡県:8"
	if s := strings.Join(got, " "); s != want {
		t.Errorf("trips = %s\nwant    %s", s, want)
	}
	if tr := c.byID["400"].trip; tr == nil || tr.Region != "福岡県" {
		t.Error("沒座標的照片應該併入當天的地點")
	}
	if c.byID["600"].trip != nil || c.byID["700"].trip != nil {
		t.Error("張數不足或沒有日期的照片不該有旅程")
	}
	if got := c.tripBySlug["2015-09-02-福岡県"].Dates(); got != "9 月 2 日至 5 日" {
		t.Errorf("Dates = %q", got)
	}
}

func TestReadPicks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "picks.list")
	os.WriteFile(path, []byte("# 12345678901 註解\n\n21439717041\n  30642626574 # 明治神宮\n"+
		"https://photos.toomore.net/p/29049842532-西日暮里\nhttps://www.flickr.com/photos/toomore/21460909376/\n21439717041\nabc\n"), 0o600)
	got := readPicks(path)
	want := []string{"21439717041", "30642626574", "29049842532", "21460909376", "21439717041"}
	if !slices.Equal(got, want) {
		t.Errorf("readPicks = %v, want %v", got, want)
	}
	c := newCatalog([]db.CatalogRow{{ID: "21439717041"}, {ID: "29049842532"}})
	c.setPicks(got)
	if s := ids(c.picks); s != "21439717041 29049842532" {
		t.Errorf("picks = %s：要去除重複與不存在的照片", s)
	}
	if readPicks(path+".missing") != nil {
		t.Error("沒有檔案時應該是空清單")
	}
}

func TestTripGearAndPicksPages(t *testing.T) {
	a := newTestApp(t, []string{"a"})
	rows := shots(100, 5, "2015-09-02", "日本", "福岡県")
	rows[0].Tags = []string{"FM2"}
	c := newCatalog(rows)
	a.cat.Store(c)
	mux := http.NewServeMux()
	mux.HandleFunc("/trips/{$}", a.tripIndex)
	mux.HandleFunc("/trips/{slug}", a.trip)
	mux.HandleFunc("/gear/{$}", a.gearIndex)
	mux.HandleFunc("/gear/{slug}", a.gearPage)
	mux.HandleFunc("/picks/{$}", a.picks)
	check := func(want map[string]int) {
		t.Helper()
		for path, code := range want {
			if w := get(mux, path); w.Code != code {
				t.Errorf("GET %s = %d, want %d", path, w.Code, code)
			}
		}
	}
	check(map[string]int{
		"/trips/": 200, c.trips[0].URL(): 200, "/trips/nope": 404,
		"/gear/": 200, "/gear/nikon-fm2": 200, "/gear/canon-6d": 404, "/gear/nope": 404,
		"/picks/": 404,
	})
	c.setPicks([]string{"101"})
	check(map[string]int{"/picks/": 200})
}

func TestGearSlugsAreUnique(t *testing.T) {
	seen := make(map[string]bool)
	for _, group := range gearGroups {
		for _, g := range group.Items {
			if seen[g.Slug] {
				t.Errorf("重複的 slug: %s", g.Slug)
			}
			seen[g.Slug] = true
			for _, tag := range g.Tags {
				if tag != strings.ToLower(tag) {
					t.Errorf("%s 的標籤要小寫: %s", g.Slug, tag)
				}
			}
		}
	}
}
