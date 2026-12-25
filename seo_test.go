package main

import (
	"encoding/xml"
	"net/http"
	"strings"
	"testing"

	"github.com/toomore/toomorephotos/db"
)

// These spellings are what search engines have indexed; see photoURL.
func TestPhotoURL(t *testing.T) {
	for title, want := range map[string]string{
		"":                       "/p/1-",
		"貓 相島 Ainoshima, X":      "/p/1-%E8%B2%93-%E7%9B%B8%E5%B3%B6-Ainoshima,-X",
		"祇園 / Lomo LC-A+":        "/p/1-%E7%A5%87%E5%9C%92-/-Lomo-LC-A+",
		"Mito (eki) Traveler's":  "/p/1-Mito-%28eki%29-Traveler%27s",
		"Tokyo #DutchAngle? 50%": "/p/1-Tokyo-%23DutchAngle%3F-50%25",
	} {
		if got := photoURL("1", title); got != want {
			t.Errorf("photoURL(%q) = %s, want %s", title, got, want)
		}
	}
}

func TestSearchTitleAndDescription(t *testing.T) {
	okinawa := &catPhoto{CatalogRow: db.CatalogRow{Country: "日本", Region: "沖縄県", Taken: day("2015-10-25")}}
	kyoto := &catPhoto{CatalogRow: db.CatalogRow{Country: "日本", Region: "京都府"}}
	for _, tt := range []struct {
		title string
		p     *catPhoto
		want  string
	}{
		{"仲泊海岸 Nakadomari", okinawa, "仲泊海岸 Nakadomari（沖縄県，2015 年）"},
		{"IMG_4881 美國村", okinawa, "美國村（沖縄県，2015 年）"},
		{"IMG_4881", okinawa, "IMG_4881（沖縄県，2015 年）"},
		{"2015 沖縄 海", okinawa, "2015 沖縄 海"},
		{"", okinawa, "沖縄県，2015 年"},
		{"京都 Kyoto", kyoto, "京都 Kyoto"},
		{"東京 Tokyo", kyoto, "東京 Tokyo（京都府）"},
		{"標題", nil, "標題"},
		{"", nil, ""},
	} {
		if got := searchTitle(tt.title, tt.p); got != tt.want {
			t.Errorf("searchTitle(%q) = %q, want %q", tt.title, got, tt.want)
		}
	}
	if got := searchDescription("2015/10/25 海邊。\n\nNikon FM2", okinawa); got != "沖縄県，2015 年 10 月 25 日拍攝。海邊。 Nikon FM2" {
		t.Errorf("searchDescription = %q", got)
	}
	if got := searchDescription("2015/10/25 海邊", nil); got != "2015/10/25 海邊" {
		t.Errorf("沒有資料時不該改動: %q", got)
	}
}

func TestSitemapUsesCanonicalURLs(t *testing.T) {
	a, h := newCatalogApp(t, 0)
	a.cat.Store(newCatalog([]db.CatalogRow{{ID: testPhotoID, Title: "test & LC-A+", Farm: 6, Server: "1", Secret: "s", Tags: []string{"tokyo night"}}}))
	h.(*http.ServeMux).HandleFunc("/sitemap/", a.sitemap)
	w := get(h, "/sitemap/")
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/xml") {
		t.Errorf("Content-Type = %q", ct)
	}
	var doc struct {
		URLs []struct {
			Loc   string `xml:"loc"`
			Image string `xml:"http://www.google.com/schemas/sitemap-image/1.1 image>loc"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal(w.Body.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	last := doc.URLs[len(doc.URLs)-1]
	if last.Loc != siteURL+"/p/"+testPhotoID+"-test-&-LC-A+" {
		t.Errorf("loc = %s", last.Loc)
	}
	if !strings.Contains(w.Body.String(), "<image:loc>https://photos.toomore.net/f/b/6/1/s/"+testPhotoID+".jpg</image:loc>") {
		t.Error("sitemap 沒有列出圖片")
	}
	if doc.URLs[0].Loc != siteURL+"/" {
		t.Errorf("第一筆應該是首頁: %s", doc.URLs[0].Loc)
	}
}

func TestSharePreviews(t *testing.T) {
	_, h := newCatalogApp(t, 3)
	for _, path := range []string{"/t/", "/t/tokyo%20night"} {
		if body := get(h, path).Body.String(); !strings.Contains(body, `<meta property="og:image" content="https://photos.toomore.net/f/b/`) {
			t.Errorf("%s 沒有分享預覽圖", path)
		}
	}
}
