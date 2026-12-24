package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/toomore/lazyflickrgo/flickr"
	"github.com/toomore/lazyflickrgo/jsonstruct"
	"github.com/toomore/toomorephotos/cache"
	"github.com/toomore/toomorephotos/db"
)

const foreignPhotoID = "999"

// fakeFlickr answers photos.getInfo without the network: foreignPhotoID belongs
// to another account, every other id to testUserID.
type fakeFlickr struct{}

func (fakeFlickr) RoundTrip(r *http.Request) (*http.Response, error) {
	body := `{"stat":"fail"}`
	if q := r.URL.Query(); q.Get("method") == "flickr.photos.getInfo" {
		id, owner := q.Get("photo_id"), testUserID
		if id == foreignPhotoID {
			owner = "1@N00"
		}
		body = fmt.Sprintf(`{"stat":"ok","photo":{"id":%q,"secret":"aa","server":"1","farm":1,`+
			`"owner":{"nsid":%q},"title":{"_content":"t"},"dates":{"posted":"1"},"tags":{"tag":[{"raw":"japan"}]}}}`, id, owner)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    r,
	}, nil
}

func newFakeFlickrApp(t *testing.T) *App {
	t.Helper()
	orig := http.DefaultTransport
	http.DefaultTransport = fakeFlickr{}
	t.Cleanup(func() { http.DefaultTransport = orig })
	return &App{
		// lazyflickrgo 會把回應存在磁碟 24 小時，每次換 key 才不會讀到上一輪的
		Flickr:        flickr.NewFlickr(fmt.Sprint(time.Now().UnixNano()), "s"),
		UserID:        testUserID,
		Cache:         cache.NewMemoryCache(),
		PhotoPageExpr: regexp.MustCompile(`/p/([0-9]+)-?(.+)?`),
		PhotoCacheTTL: time.Hour,
	}
}

func TestForeignPhotoIsNotCached(t *testing.T) {
	a := newFakeFlickrApp(t)
	w := httptest.NewRecorder()
	a.photo(w, httptest.NewRequest(http.MethodGet, "/p/"+foreignPhotoID, nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}

	var info jsonstruct.PhotosGetInfo
	if ok, _ := a.Cache.Get(context.Background(), "photo:"+foreignPhotoID, &info); ok {
		t.Error("別人的照片被寫入快取")
	}
	// 自己的照片仍然要快取
	a.getCachedPhotosGetInfo("123")
	if ok, _ := a.Cache.Get(context.Background(), "photo:123", &info); !ok {
		t.Error("自己的照片沒有寫入快取")
	}
}

// TestForeignPhotoIsNotStored needs PostgreSQL; see db/views_test.go for the
// TEST_DATABASE_URL setup.
func TestForeignPhotoIsNotStored(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL 未設定，略過需要 PostgreSQL 的測試")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(d.Close) // 不用 defer：要晚於下面刪資料的 Cleanup
	if err := d.InitSchema(ctx); err != nil {
		t.Fatalf("InitSchema: %v", err)
	}
	a := newFakeFlickrApp(t)
	a.DB = d
	t.Cleanup(func() {
		_, _ = d.Pool().Exec(ctx, `DELETE FROM photos WHERE photo_id IN ($1, '123')`, foreignPhotoID)
	})

	a.photo(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/p/"+foreignPhotoID, nil))
	if _, _, _, ok := d.GetPhoto(ctx, foreignPhotoID); ok {
		t.Error("別人的照片被寫入 DB")
	}
	a.getCachedPhotosGetInfo("123")
	if _, _, _, ok := d.GetPhoto(ctx, "123"); !ok {
		t.Error("自己的照片沒有寫入 DB")
	}
}
