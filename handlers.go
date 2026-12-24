package main

import (
	"crypto/md5"
	"fmt"
	"hash"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/toomore/lazyflickrgo/jsonstruct"
)

func logs(r *http.Request, note string) {
	log.Println(clientIP(r), r.Method, r.RequestURI, r.UserAgent(), note)
}

// clientIP returns the visitor's address. In production nginx sets X-Real-Ip
// to the Cloudflare edge, so prefer the CF-Connecting-IP header Cloudflare adds.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	return r.Header.Get("X-Real-Ip")
}

func (a *App) serveSingle(pattern string, filename string) {
	if file, err := os.ReadFile(filename); err == nil {
		h := md5.New()
		h.Write(file)
		a.HashCache[filename] = fmt.Sprintf("W/\"%x\"", h.Sum(nil))
	}

	hashCache := a.HashCache
	http.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		logs(r, "[static]")
		if r.Header.Get("If-None-Match") == hashCache[filename] {
			logs(r, "[304]")
			w.WriteHeader(http.StatusNotModified)
		} else {
			w.Header().Set("ETag", hashCache[filename])
			http.ServeFile(w, r, filename)
		}
	})
}

func (a *App) index(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	modValue := tagIndex(r.URL.Query().Get("t"), len(a.Tags), time.Now())
	etagStr := fmt.Sprintf("W/\"%d-%s-%d-%s\"", modValue, a.Tags[modValue], time.Now().YearDay(), a.Version)

	w.Header().Set("X-Tags", a.Tags[modValue])
	w.Header().Set("X-Github", "github.com/toomore/toomorephotos")

	if r.Header.Get("If-None-Match") == etagStr {
		logs(r, "[304]")
		w.WriteHeader(http.StatusNotModified)
	} else {
		w.Header().Set("ETag", etagStr)
		w.Header().Set("Cache-Control", "max-age=120")
		c := a.catalog()
		var result []tile
		if c != nil {
			result = c.Tagged(a.Tags[modValue])
		}
		if len(result) == 0 {
			result = publicTiles(a.getCachedFromSearch(a.Tags[modValue]))
		}
		wall := dailyPick(result, a.Tags[modValue], time.Now().YearDay(), indexPhotoCount)
		var featured *tile
		if c != nil {
			if len(c.picks) >= minFeaturedPicks {
				featured = &c.picks[time.Now().YearDay()%len(c.picks)]
			} else {
				featured = &c.photos[time.Now().YearDay()%len(c.photos)].tile
			}
		} else if all := publicTiles(a.getCachedAllPhotos()); len(all) > 0 {
			f := all[time.Now().YearDay()%len(all)]
			f.W, f.H, _ = a.getCachedPhotosGetSizes(f.ID)
			featured = &f
		}
		if featured != nil && (featured.W <= 0 || featured.H <= 0) {
			f := *featured
			f.W, f.H = fallbackWidth, fallbackHeight
			featured = &f
		}
		data := struct {
			R          []tile
			L          []tile
			Featured   *tile
			Theme      string
			ThemeURL   string
			ThemeCount int
			Themes     []link
		}{
			R: wall, L: wall[:min(len(wall), indexPrefetchCount)], Featured: featured,
			Theme: c.tagLabel(a.Tags[modValue]), ThemeCount: len(result), Themes: a.themes(c),
		}
		if c != nil {
			data.ThemeURL = tagURL(a.Tags[modValue])
		}
		if err := a.TplIndex.Execute(w, data); err != nil {
			log.Printf("template execute error: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
	}
}

const (
	// fallbackWidth and fallbackHeight shape the frame (4:3) when a photo's size
	// is unknown.
	fallbackWidth  = 1024
	fallbackHeight = 768
	// indexPhotoCount caps the wall. A tag can hold thousands of photos, and
	// rendering all of them made the homepage 539 KB for "japan".
	indexPhotoCount = 100
	// indexPrefetchCount is how many of those photo pages get rel="prefetch".
	indexPrefetchCount = 30
)

// dailyPick selects photos that stay the same for a given tag and day, so the
// page still matches its ETag and whatever Cloudflare cached, while a different
// slice of the archive surfaces each day.
//
// It walks the list with a fixed stride rather than shuffling a copy: the
// homepage is the hottest page here, and copying a few thousand structs per
// request is the kind of allocation the 2026-07 memory incident was made of.
func dailyPick[T any](photos []T, tag string, day, n int) []T {
	total := len(photos)
	if total <= n {
		return photos
	}

	h := uint32(2166136261) // FNV-1a over the tag and the day
	for _, c := range tag {
		h = (h ^ uint32(c)) * 16777619
	}
	h = (h ^ uint32(day)) * 16777619

	start := int(h % uint32(total))
	// A stride coprime with the length never repeats a photo; 1 always is, so
	// the search terminates.
	stride := int(h>>8)%(total-1) + 1
	for gcd(stride, total) != 1 {
		stride++
		if stride >= total {
			stride = 1
		}
	}

	picked := make([]T, 0, n)
	for i := 0; i < n; i++ {
		picked = append(picked, photos[(start+i*stride)%total])
	}
	return picked
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// tagIndex picks the homepage tag: ?t=N when given, otherwise rotate by minute.
// The result is always in [0, n), including for negative N.
func tagIndex(t string, n int, now time.Time) int {
	v, err := strconv.Atoi(t)
	if err != nil {
		v = now.Minute()
	}
	v %= n
	if v < 0 {
		v += n
	}
	return v
}

func (a *App) photo(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	match := a.PhotoPageExpr.FindStringSubmatch(r.RequestURI)
	var photono string
	if len(match) >= 2 {
		photono = match[1]
	}

	if photono == "" {
		a.notFound(w, r)
		return
	}
	photoinfo := a.getCachedPhotosGetInfo(photono)

	var etaghex hash.Hash
	var etagStr string
	var prev, next *tile
	var related []tile
	var trip *Trip
	if photoinfo.Common.Stat == "ok" {
		etaghex = md5.New()
		io.WriteString(etaghex, photoinfo.Photo.Title.Content)
		io.WriteString(etaghex, photoinfo.Photo.Description.Content)
		io.WriteString(etaghex, a.Version)
		c := a.catalog()
		if c != nil {
			prev, next = c.Neighbors(photono)
			related = c.Related(photono)
			if p := c.byID[photono]; p != nil && p.trip != nil {
				trip = p.trip
				fmt.Fprintf(etaghex, "%s %d|", trip.Slug, trip.Count())
			}
		}
		// The links around the photo change when new work is uploaded.
		for _, t := range append([]*tile{prev, next}, tilePtrs(related)...) {
			if t != nil {
				io.WriteString(etaghex, t.ID)
			}
			io.WriteString(etaghex, "|") // keeps "only prev" apart from "only next"
		}
		etagStr = fmt.Sprintf("W/\"%x\"", etaghex.Sum(nil))
	} else {
		a.notFound(w, r)
		return
	}

	if photoinfo.Photo.Owner.Nsid != a.UserID {
		a.notFound(w, r)
		return
	}

	// Without it nginx's proxy_cache never stores /p/. Set before the 304 branch
	// so revalidated responses carry it too.
	w.Header().Set("Cache-Control", "max-age=600")
	if r.Header.Get("If-None-Match") == etagStr {
		logs(r, "[304]")
		w.WriteHeader(http.StatusNotModified)
	} else {
		w.Header().Set("ETag", etagStr)
		width, height := int64(fallbackWidth), int64(fallbackHeight)
		if w, h, ok := a.getCachedPhotosGetSizes(photono); ok {
			width, height = w, h
		}
		if len(related) == 0 {
			var tagRaws []string
			for _, t := range photoinfo.Photo.Tags.Tag {
				tagRaws = append(tagRaws, t.Raw)
			}
			related = publicTiles(a.getCachedRelatedPhotos(photono, tagRaws))
		}
		data := struct {
			Photo         interface{}
			Width         int64
			Height        int64
			RelatedPhotos []tile
			Prev, Next    *tile
			Trip          *Trip
			MapboxToken   string
		}{photoinfo.Photo, width, height, related, prev, next, trip, a.MapboxToken}
		if err := a.TplPhoto.Execute(w, data); err != nil {
			log.Printf("template execute error: %v", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		}
	}
}

func tilePtrs(ts []tile) []*tile {
	out := make([]*tile, len(ts))
	for i := range ts {
		out[i] = &ts[i]
	}
	return out
}

func (a *App) sitemap(w http.ResponseWriter, r *http.Request) {
	result := a.getCachedAllPhotos()
	tags := make([]int, len(a.Tags))
	for i := range a.Tags {
		tags[i] = i
	}
	var pages []string
	if c := a.catalog(); c != nil {
		for _, l := range a.nav() {
			pages = append(pages, l.URL)
		}
		for _, t := range c.trips {
			pages = append(pages, t.URL())
		}
		for _, group := range gearGroups {
			for _, g := range group.Items {
				if len(c.withGear(g)) > 0 {
					pages = append(pages, "/gear/"+g.Slug)
				}
			}
		}
		for _, l := range a.themes(c) {
			pages = append(pages, l.URL)
		}
	}
	data := struct {
		R     []jsonstruct.Photo
		T     []int
		Pages []string
	}{result, tags, pages}
	if err := a.TplSitemap.Execute(w, data); err != nil {
		log.Printf("template execute error: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// notFoundPage is a full HTML document (title, lang, way back home) so the
// 404 meets WCAG 2.4.2 / 3.1.1 instead of being a bare line of text.
const notFoundPage = `<!doctype html>
<html lang="zh-Hant">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
<title>找不到這張照片 - Toomore Photos</title>
<style>
body{margin:0;padding:48px 16px;background:#f6f6f6;color:#222;font-family:sans-serif;line-height:1.6;text-align:center}
h1{font-size:20px;font-weight:normal;margin:0 0 8px}
p{margin:0 0 16px}
a{color:#1f6fb2}
</style>
</head>
<body>
<main>
<h1>找不到這張照片</h1>
<p lang="en">Maybe not in this timeline ... (35.701099, 139.738557)</p>
<p><a href="/">回到 Toomore Photos 首頁</a></p>
</main>
</body>
</html>
`

func (a *App) notFound(w http.ResponseWriter, r *http.Request) {
	logs(r, "[!] Page Not Found")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte(notFoundPage))
}

func (a *App) health(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
}
