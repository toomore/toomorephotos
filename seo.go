package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const siteURL = "https://photos.toomore.net"

// photoURL is the canonical path of a photo page: /p/{id}-{title}. The handler
// only reads the id, but search engines have indexed exactly this spelling, so
// characters must keep being escaped the way they always were.
func photoURL(id, title string) string {
	var b strings.Builder
	b.WriteString("/p/" + id + "-")
	for _, c := range []byte(strings.ReplaceAll(title, " ", "-")) {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9',
			strings.IndexByte("-._~!$&*+,/:;=@[]", c) >= 0:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func (t tile) URL() string { return photoURL(t.ID, t.Title) }

// ImageURL is the absolute URL of the 1024px image, for previews and crawlers.
func (t tile) ImageURL() string {
	return fmt.Sprintf("%s/f/b/%d/%s/%s/%s.jpg", siteURL, t.Farm, t.Server, t.Secret, t.ID)
}

var (
	// cameraNameExpr matches the file name some titles start with ("IMG_4881 ").
	cameraNameExpr = regexp.MustCompile(`^(?:IMG|DSC|DSCF|DSCN)[_-]?\d+\s+`)
	regionSuffix   = regexp.MustCompile(`[都府県縣市]$`) // 京都府 -> 京都
	leadingDate    = regexp.MustCompile(`^\s*\d{4}[-/]\d{1,2}[-/]\d{1,2}\s*`)
)

// searchTitle is the page title: the photo's own title plus the place and year
// people search for, unless the title already has them.
func searchTitle(title string, p *catPhoto) string {
	title = strings.TrimSpace(title)
	if rest := cameraNameExpr.ReplaceAllString(title, ""); rest != "" {
		title = rest
	}
	var extra []string
	if p != nil {
		if _, region := placeOf(p); region != "" && !strings.Contains(title, regionSuffix.ReplaceAllString(region, "")) {
			extra = append(extra, region)
		}
		if p.Taken != nil && !strings.Contains(title, p.Taken.Format("2006")) {
			extra = append(extra, p.Taken.Format("2006 年"))
		}
	}
	if len(extra) == 0 {
		return title
	}
	if title == "" {
		return strings.Join(extra, "，")
	}
	return title + "（" + strings.Join(extra, "，") + "）"
}

// searchDescription puts the place and date in front of the photo's own text.
func searchDescription(desc string, p *catPhoto) string {
	desc = strings.Join(strings.Fields(desc), " ")
	var lead []string
	if p != nil {
		if _, region := placeOf(p); region != "" {
			lead = append(lead, region)
		}
		if p.Taken != nil {
			lead = append(lead, p.Taken.Format("2006 年 1 月 2 日")+"拍攝")
			desc = leadingDate.ReplaceAllString(desc, "")
		}
	}
	if len(lead) == 0 {
		return desc
	}
	return strings.TrimSpace(strings.Join(lead, "，") + "。" + desc)
}

type sitemapImage struct {
	Loc string `xml:"image:loc"`
}

type sitemapEntry struct {
	Loc   string        `xml:"loc"`
	Image *sitemapImage `xml:"image:image,omitempty"`
}

type sitemapDoc struct {
	XMLName xml.Name       `xml:"urlset"`
	NS      string         `xml:"xmlns,attr"`
	ImageNS string         `xml:"xmlns:image,attr"`
	URLs    []sitemapEntry `xml:"url"`
}

// sitemap lists every page under its canonical URL, photos with their image.
func (a *App) sitemap(w http.ResponseWriter, r *http.Request) {
	doc := sitemapDoc{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", ImageNS: "http://www.google.com/schemas/sitemap-image/1.1"}
	add := func(path string) { doc.URLs = append(doc.URLs, sitemapEntry{Loc: siteURL + path}) }
	add("/")
	var photos []tile
	if c := a.catalog(); c != nil {
		for _, l := range a.nav() {
			add(l.URL)
		}
		for _, t := range c.trips {
			add(t.URL())
		}
		for _, group := range gearGroups {
			for _, g := range group.Items {
				if len(c.withGear(g)) > 0 {
					add("/gear/" + g.Slug)
				}
			}
		}
		for _, l := range a.themes(c) {
			add(l.URL)
		}
		for i := len(c.photos) - 1; i >= 0; i-- {
			photos = append(photos, c.photos[i].tile)
		}
	} else {
		photos = publicTiles(a.getCachedAllPhotos())
	}
	for _, p := range photos {
		doc.URLs = append(doc.URLs, sitemapEntry{Loc: siteURL + p.URL(), Image: &sitemapImage{Loc: p.ImageURL()}})
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	if err := xml.NewEncoder(&buf).Encode(doc); err != nil {
		log.Println("sitemap:", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", fmt.Sprintf("max-age=%d", int(time.Hour.Seconds())))
	w.Write(buf.Bytes())
}
