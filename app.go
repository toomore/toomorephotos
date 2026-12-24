package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/toomore/lazyflickrgo/flickr"
	"github.com/toomore/lazyflickrgo/jsonstruct"
	"github.com/toomore/toomorephotos/cache"
	"github.com/toomore/toomorephotos/db"
	"golang.org/x/sync/singleflight"
)

// maxConcurrentFlickr caps how many requests may fan out to the Flickr API at
// the same time. Each fan-out accumulates a whole tag's photo list (~4k
// entries, ~1.3 MB), so leaving it unbounded let a scraper burst on /p/ grow
// the process to 1.4 GB and OOM the 2 GB host (2026-07-30, 2026-08-03).
const maxConcurrentFlickr = 4

// How long a request waits for a Flickr slot before giving up. Related photos
// are decorative so they give up quickly; the rest are load-bearing and wait
// a little longer.
const (
	relatedFlickrWait = 2 * time.Second
	defaultFlickrWait = 5 * time.Second
	// emptyCacheTTL keeps one empty or failed Flickr answer from blanking a
	// page for the whole TTL. On 2026-09-18 an empty tag search was cached like
	// a real result and left the homepage empty for 10 minutes at a time.
	emptyCacheTTL = 30 * time.Second
	// photoMissTTL spares Flickr from repeated requests for ids that are not
	// ours, without hiding a photo for long once it is made public.
	photoMissTTL = 10 * time.Minute
)

type App struct {
	Flickr        *flickr.Flickr
	API           *flickrAPI
	Licenses      map[string]jsonstruct.License
	Tags          []string
	UserID        string
	TplIndex      *template.Template
	TplPhoto      *template.Template
	TplList       *template.Template
	TplCards      *template.Template
	TplPicks      *template.Template
	TplSitemap    *template.Template
	HashCache     map[string]string
	Version       string
	PhotoPageExpr *regexp.Regexp

	Cache cache.Cache
	DB    *db.DB

	// Views batches photo page views; nil when DATABASE_URL is unset.
	Views viewRecorder

	MapboxToken string

	IndexCacheTTL         time.Duration
	PhotoCacheTTL         time.Duration
	PhotoSizesCacheTTL    time.Duration
	RelatedPhotosCacheTTL time.Duration
	SitemapCacheTTL       time.Duration
	FeedCacheTTL          time.Duration

	// cat is the current catalog snapshot; read it through catalog().
	cat atomic.Pointer[Catalog]

	// flight collapses concurrent misses for the same cache key into one
	// Flickr fetch.
	flight singleflight.Group
	// flickrSem bounds concurrent Flickr fan-out; see maxConcurrentFlickr.
	flickrSem chan struct{}
}

// acquireFlickr takes a slot on the Flickr fan-out semaphore, waiting at most
// wait for one. Callers must call releaseFlickr only when it returns true.
func (a *App) acquireFlickr(wait time.Duration) bool {
	if a.flickrSem == nil {
		return true
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case a.flickrSem <- struct{}{}:
		return true
	case <-timer.C:
		return false
	}
}

func (a *App) releaseFlickr() {
	if a.flickrSem == nil {
		return
	}
	<-a.flickrSem
}

// parsePage builds one page template on top of the shared base.
func parsePage(funcs template.FuncMap, page string) (*template.Template, error) {
	return template.New("base.htm").Funcs(funcs).ParseFiles("./base.htm", page)
}

// siteVersion hashes everything that shapes a page besides its data. It goes
// into the ETags and the stylesheet URL, so a redesign is never answered with
// a 304 for the old layout.
func siteVersion() string {
	h := sha256.New()
	for _, pattern := range []string{"*.htm", "site_min.css"} {
		files, _ := filepath.Glob(pattern) // sorted
		for _, name := range files {
			if b, err := os.ReadFile(name); err == nil {
				h.Write(b)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:5])
}

func newTemplateFuncs(licenses map[string]jsonstruct.License) template.FuncMap {
	version := siteVersion()
	return template.FuncMap{
		"tagURL":      tagURL,
		"siteNav":     func() []link { return nil }, // NewApp replaces it
		"siteVersion": func() string { return version },
		"isHTML": func(content string) (template.HTML, error) {
			return template.HTML(strings.Replace(content, "\n", "<br>", -1)), nil
		},
		"isAltDesc": func(content string) string {
			return strings.Replace(content, "\n", " ", -1)
		},
		"isJSONContent": func(content string) string {
			content = strings.Replace(content, "\"", "\\u0022", -1)
			content = strings.Replace(content, "<", "\\u003c", -1)
			content = strings.Replace(content, ">", "\\u003e", -1)
			content = strings.Replace(content, "&", "\\u0026", -1)
			content = strings.Replace(content, "+", "\\u002b", -1)
			return content
		},
		"replaceHover": func(content string) string {
			return strings.Replace(content, " ", "-", -1)
		},
		"toKeywords": func(data jsonstruct.Tags) string {
			str := make([]string, len(data.Tag))
			for i, tag := range data.Tag {
				str[i] = tag.Raw
			}
			return strings.Join(str, ",")
		},
		"licensesName": func(lno string) string {
			return licenses[lno].Name
		},
		"licensesURL": func(lno string) string {
			return licenses[lno].URL
		},
		"iso8601": func(stamp string) string {
			ts, err := time.Parse("2006-01-02 15:04:05", stamp)
			if err == nil {
				return ts.Format(time.RFC3339)
			}
			times, _ := strconv.Atoi(stamp)
			return time.Unix(int64(times), 0).Format(time.RFC3339)
		},
	}
}

func NewApp() (*App, error) {
	tags, err := getTags("./tags.txt")
	if err != nil {
		return nil, fmt.Errorf("無法讀取 tags.txt，請確認檔案存在並編輯加入至少一個標籤: %w", err)
	}
	if len(tags) == 0 {
		return nil, &appError{msg: "tags.txt 為空，請編輯加入至少一個標籤"}
	}
	log.Println("Tags:", tags)

	requiredEnv := []string{"FLICKRAPIKEY", "FLICKRSECRET", "FLICKRUSER"}
	for _, key := range requiredEnv {
		if os.Getenv(key) == "" {
			return nil, &appError{msg: "缺少必要環境變數 " + key + "，請設定後再啟動"}
		}
	}

	f := flickr.NewFlickr(os.Getenv("FLICKRAPIKEY"), os.Getenv("FLICKRSECRET"))
	userID := os.Getenv("FLICKRUSER")

	licenses := make(map[string]jsonstruct.License)
	for _, data := range f.PhotosLicensesGetInfo().Licenses.License {
		if data.URL == "" {
			data.URL = "https://toomore.net/"
		}
		licenseID := strconv.FormatInt(data.ID, 10)
		licenses[licenseID] = data
	}
	log.Printf("Licenses: %+v", licenses)

	var app *App // set before the first request is served
	funcs := newTemplateFuncs(licenses)
	funcs["siteNav"] = func() []link { return app.nav() }

	tplIndex, err := parsePage(funcs, "./index.htm")
	if err != nil {
		return nil, err
	}

	tplPhoto, err := parsePage(funcs, "./photo.htm")
	if err != nil {
		return nil, err
	}

	tplList, err := parsePage(funcs, "./list.htm")
	if err != nil {
		return nil, err
	}
	tplPicks, err := parsePage(funcs, "./picks.htm")
	if err != nil {
		return nil, err
	}
	tplCards, err := parsePage(funcs, "./cards.htm")
	if err != nil {
		return nil, err
	}

	tplSitemap, err := template.ParseFiles("./sitemap.htm")
	if err != nil {
		return nil, err
	}

	var database *db.DB
	if url := os.Getenv("DATABASE_URL"); url != "" {
		var err error
		database, err = db.Open(context.Background(), url)
		if err != nil {
			return nil, fmt.Errorf("DATABASE_URL 連線失敗: %w", err)
		}
		if err := database.InitSchema(context.Background()); err != nil {
			database.Close()
			return nil, fmt.Errorf("DB schema 初始化失敗: %w", err)
		}
	} else {
		log.Println("DB: DATABASE_URL 未設定，跳過本地資料庫")
	}

	app = &App{
		Flickr:                f,
		API:                   newFlickrAPI(os.Getenv("FLICKRAPIKEY")),
		Licenses:              licenses,
		Tags:                  tags,
		UserID:                userID,
		TplIndex:              tplIndex,
		TplPhoto:              tplPhoto,
		TplList:               tplList,
		TplCards:              tplCards,
		TplPicks:              tplPicks,
		TplSitemap:            tplSitemap,
		HashCache:             make(map[string]string),
		Version:               siteVersion(),
		PhotoPageExpr:         regexp.MustCompile(`/p/([0-9]+)-?(.+)?`),
		Cache:                 cache.New(),
		DB:                    database,
		MapboxToken:           os.Getenv("MAPBOX_ACCESS_TOKEN"),
		IndexCacheTTL:         10 * time.Minute,
		PhotoCacheTTL:         30 * 24 * time.Hour,  // 30 天
		PhotoSizesCacheTTL:    365 * 24 * time.Hour, // 365 天
		RelatedPhotosCacheTTL: 24 * time.Hour,
		SitemapCacheTTL:       30 * time.Minute,
		FeedCacheTTL:          30 * time.Minute,
		flickrSem:             make(chan struct{}, maxConcurrentFlickr),
	}
	return app, nil
}

type appError struct {
	msg string
}

func (e *appError) Error() string {
	return e.msg
}
