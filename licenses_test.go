package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(body string) *http.Response {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// The site has to start while Flickr is down and pick the names up later.
func TestLicensesSurviveOutage(t *testing.T) {
	var calls atomic.Int32
	api := newFlickrAPI("k")
	api.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		if calls.Add(1) < 3 {
			return nil, errors.New("connection refused")
		}
		return respond(`{"stat":"ok","licenses":{"license":[{"id":4,"name":"CC BY 2.0","url":"https://cc/"},{"id":7,"name":"None","url":""}]}}`), nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newTestApp(t, []string{"a"})
	a.Licenses = &licenseTable{}
	a.Licenses.start(ctx, api, time.Millisecond)
	for deadline := time.Now().Add(2 * time.Second); a.Licenses.get("4").Name == ""; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("恢復連線後沒有補上授權名稱")
		}
	}
	if got := a.Licenses.get("7").URL; got != "https://toomore.net/" {
		t.Errorf("沒有連結的授權 = %q", got)
	}
}

func TestSearchReadsAllPagesOrFails(t *testing.T) {
	api := newFlickrAPI("k")
	fail := false
	api.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("tags") != "agfa,japan" || q.Get("tag_mode") != "all" || q.Get("user_id") != "ME" {
			t.Errorf("參數不對: %v", q)
		}
		if q.Get("page") == "2" {
			if fail {
				return respond(`{"stat":"fail","code":105}`), nil
			}
			return respond(`{"stat":"ok","photos":{"page":2,"pages":2,"photo":[{"id":"3","ispublic":1}]}}`), nil
		}
		return respond(`{"stat":"ok","photos":{"page":1,"pages":2,"photo":[{"id":"1","ispublic":1},{"id":"2","ispublic":0}]}}`), nil
	})
	photos, err := api.search(context.Background(), "ME", "agfa,japan", "all")
	if err != nil || len(photos) != 2 || photos[0].ID != "1" || photos[1].ID != "3" {
		t.Errorf("search = %+v, %v", photos, err)
	}
	fail = true
	if photos, err := api.search(context.Background(), "ME", "agfa,japan", "all"); err == nil {
		t.Errorf("少一頁應該回報錯誤，卻得到 %d 張", len(photos))
	}
}
