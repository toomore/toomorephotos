package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/toomore/lazyflickrgo/jsonstruct"
	"github.com/toomore/toomorephotos/cache"
	"github.com/toomore/toomorephotos/db"
)

// flickrStub answers the three methods sync uses. info maps a photo id to the
// raw getInfo response; "" means the connection breaks.
type flickrStub struct {
	list string
	info map[string]string
}

func (s flickrStub) RoundTrip(r *http.Request) (*http.Response, error) {
	q := r.URL.Query()
	body := `{"stat":"fail","code":1,"message":"Photo not found"}`
	switch q.Get("method") {
	case "flickr.photos.search":
		body = s.list
	case "flickr.photos.getSizes":
		body = `{"stat":"fail","code":105,"message":"Service currently unavailable"}`
	case "flickr.photos.getInfo":
		if b, ok := s.info[q.Get("photo_id")]; ok {
			body = b
		}
	}
	if body == "" {
		return nil, errors.New("connection reset")
	}
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func infoJSON(id, title string, tags ...string) string {
	var raw []string
	for _, t := range tags {
		raw = append(raw, fmt.Sprintf(`{"raw":%q}`, t))
	}
	return fmt.Sprintf(`{"stat":"ok","photo":{"id":%q,"owner":{"nsid":%q},"title":{"_content":%q},"dates":{"posted":"1"},"tags":{"tag":[%s]}}}`,
		id, testUserID, title, strings.Join(raw, ","))
}

func listJSON(ids ...string) string {
	var ps []string
	for _, id := range ids {
		ps = append(ps, fmt.Sprintf(`{"id":%q,"ispublic":1}`, id))
	}
	return fmt.Sprintf(`{"stat":"ok","photos":{"page":1,"pages":1,"photo":[%s]}}`, strings.Join(ps, ","))
}

// newSyncApp has photos 1 to 5 stored with title "old", tag "old" and a size.
func newSyncApp(t *testing.T, stub flickrStub) *App {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL 未設定，略過需要 PostgreSQL 的測試")
	}
	ctx := context.Background()
	d, err := db.Open(ctx, url)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(d.Close)
	if err := d.InitSchema(ctx); err != nil {
		t.Fatalf("InitSchema: %v", err)
	}
	clean := func() { _, _ = d.Pool().Exec(ctx, `TRUNCATE photos CASCADE`) }
	clean()
	t.Cleanup(clean)
	a := &App{API: newFlickrAPI("k"), UserID: testUserID, DB: d, Cache: cache.NewMemoryCache()}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprint(i)
		a.API.client.Transport = flickrStub{info: map[string]string{id: infoJSON(id, "old", "old")}}
		info, err := a.API.photoInfo(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.UpsertPhoto(ctx, id, info, 1024, 683); err != nil {
			t.Fatal(err)
		}
		_ = a.Cache.Set(ctx, "photo:"+id, info, time.Hour)
	}
	a.API.client.Transport = stub
	return a
}

func storedIDs(t *testing.T, a *App) string {
	t.Helper()
	ids, err := a.DB.PhotoIDs(context.Background(), testUserID)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(ids, " ")
}

func TestSyncUpdatesAndRemoves(t *testing.T) {
	a := newSyncApp(t, flickrStub{
		list: listJSON("1", "2", "6"),
		info: map[string]string{
			"1": infoJSON("1", "new", "a", "b"),
			"2": "", // 連線中斷
			// 3 已不公開
			"4": infoJSON("4", "old"), // 清單漏掉，但其實還在
			"5": `{"stat":"fail","code":100,"message":"Invalid API Key"}`,
			"6": infoJSON("6", "first"),
		},
	})
	if err := runSync(context.Background(), a, time.Millisecond, 20); err != nil {
		t.Fatal(err)
	}
	if got := storedIDs(t, a); got != "1 2 4 5 6" {
		t.Errorf("DB 剩下 %q, want \"1 2 4 5 6\"：只有明確不公開的才能移除", got)
	}
	// 快取裡還留著舊標題，網站必須顯示同步後的內容
	info := a.getCachedPhotosGetInfo("1")
	if info.Photo.Title.Content != "new" || len(info.Photo.Tags.Tag) != 2 {
		t.Errorf("同步後仍是舊資料: %q", info.Photo.Title.Content)
	}
	if _, w, h, _, _ := a.DB.GetPhoto(context.Background(), "1"); w != 1024 || h != 683 {
		t.Errorf("取不到尺寸時原值被蓋掉: %dx%d", w, h)
	}
	a.Flickr = nil
	if info := a.getCachedPhotosGetInfo("3"); info.Common.Stat == "ok" {
		t.Error("移除的照片還看得到")
	}
	if strings.Contains(storedIDs(t, a), "3") {
		t.Error("瀏覽已移除的照片又把它寫回 DB")
	}
}

func TestSyncRefusesMassRemoval(t *testing.T) {
	a := newSyncApp(t, flickrStub{list: listJSON("1"), info: map[string]string{"1": infoJSON("1", "new")}})
	if err := runSync(context.Background(), a, time.Millisecond, 3); err == nil {
		t.Error("超過上限應該回報錯誤")
	}
	if got := storedIDs(t, a); got != "1 2 3 4 5" {
		t.Errorf("超過上限時不該移除任何照片，剩下 %q", got)
	}
}

func TestSyncStopsWithoutList(t *testing.T) {
	for name, list := range map[string]string{"斷線": "", "錯誤": `{"stat":"fail","code":105}`, "不是 JSON": "<html>"} {
		a := newSyncApp(t, flickrStub{list: list})
		if err := runSync(context.Background(), a, time.Millisecond, 20); err == nil {
			t.Errorf("%s: 沒拿到清單應該回報錯誤", name)
		}
		if got := storedIDs(t, a); got != "1 2 3 4 5" {
			t.Errorf("%s: DB 不該變動，剩下 %q", name, got)
		}
	}
}

func TestUpsertPhotoIsAtomic(t *testing.T) {
	a := newSyncApp(t, flickrStub{info: map[string]string{"1": infoJSON("1", "new", "ok", strings.Repeat("x", 200))}})
	ctx := context.Background()
	info, err := a.API.photoInfo(ctx, "1")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.DB.UpsertPhoto(ctx, "1", info, 1, 1); err == nil {
		t.Fatal("過長的標籤應該寫入失敗")
	}
	rows, err := a.DB.CatalogRows(ctx, testUserID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(r db.CatalogRow) bool { return r.ID == "1" })
	if rows[i].Title != "old" || !slices.Equal(rows[i].Tags, []string{"old"}) {
		t.Errorf("寫入失敗後留下一半的資料: %q %v", rows[i].Title, rows[i].Tags)
	}
}

// A query that breaks must be an error, not an empty list that gets cached.
func TestPhotoListsReportQueryErrors(t *testing.T) {
	a := newSyncApp(t, flickrStub{})
	ctx := context.Background()
	if _, err := a.DB.Pool().Exec(ctx, `UPDATE photos SET info_json = jsonb_set(info_json, '{photo,dates,posted}', '"bad"') WHERE photo_id = '1'`); err != nil {
		t.Fatal(err)
	}
	if photos, err := a.DB.GetAllPhotos(ctx, testUserID); err == nil {
		t.Errorf("GetAllPhotos 回傳 %d 張而沒有錯誤", len(photos))
	}
	if photos, err := a.DB.GetPhotosByTag(ctx, testUserID, "old"); err == nil {
		t.Errorf("GetPhotosByTag 回傳 %d 張而沒有錯誤", len(photos))
	}
}

func TestFlickrAPIErrors(t *testing.T) {
	api := newFlickrAPI("SECRETKEY")
	for body, gone := range map[string]bool{
		`{"stat":"fail","code":1}`:   true,
		`{"stat":"fail","code":2}`:   true,
		`{"stat":"fail","code":100}`: false,
		`{"stat":"fail","code":105}`: false,
		`{}`:                         false,
		``:                           false,
	} {
		api.client.Transport = flickrStub{info: map[string]string{"1": body}}
		_, err := api.photoInfo(context.Background(), "1")
		if err == nil || errors.Is(err, errPhotoGone) != gone {
			t.Errorf("%q: err = %v, want gone=%v", body, err, gone)
		}
		if err != nil && strings.Contains(err.Error(), "SECRETKEY") {
			t.Errorf("錯誤訊息洩漏金鑰: %v", err)
		}
	}
	var sizes []jsonstruct.PhotoSize
	if _, _, ok := pickSize(sizes); ok {
		t.Error("沒有尺寸時 ok 應為 false")
	}
	sizes = []jsonstruct.PhotoSize{{Label: "Square", Width: "75", Height: "75"}, {Label: "Large", Width: "1024", Height: "683"}}
	if w, h, ok := pickSize(sizes); !ok || w != 1024 || h != 683 {
		t.Errorf("pickSize = %d %d %v", w, h, ok)
	}
}
