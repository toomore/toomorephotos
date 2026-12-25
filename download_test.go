package main

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Flickr's image servers turn away Go's default User-Agent, which made every
// download fail.
func TestDownloadIdentifiesItself(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.UserAgent(), "Go-http-client") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte("image"))
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "b.jpg")
	if n, _, err := tryDownloadOnce(srv.Client(), srv.URL, dst, 0); err != nil || n != 5 {
		t.Fatalf("tryDownloadOnce = %d, %v", n, err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "image" {
		t.Errorf("檔案內容 = %q", b)
	}
}

func TestSuffixFromSource(t *testing.T) {
	cases := map[string]string{
		"https://live.staticflickr.com/680/21531509572_59e8bfb5fa_q.jpg":  "q", // Large Square
		"https://live.staticflickr.com/680/21531509572_59e8bfb5fa_m.jpg":  "m", // Small 240
		"https://live.staticflickr.com/680/21531509572_59e8bfb5fa_s.jpg":  "s", // Square 75
		"https://live.staticflickr.com/680/21531509572_59e8bfb5fa_b.jpg":  "b", // Large 1024
		"https://live.staticflickr.com/680/21531509572_ee7e67ed44_3k.jpg": "3k",
		"https://live.staticflickr.com/680/21531509572_ddd8f109da_o.tif":  "o",
		"https://live.staticflickr.com/680/21531509572_59e8bfb5fa.jpg":    "m500", // Medium 500, no suffix
		"https://x/21531509572_59e8bfb5fa_b.jpg?size=1":                   "b",
	}
	for src, want := range cases {
		if got := suffixFromSource(src); got != want {
			t.Errorf("suffixFromSource(%q) = %q; want %q", src, got, want)
		}
	}
}

func TestExtFromURL(t *testing.T) {
	cases := map[string]string{
		"https://live.staticflickr.com/65535/123_abc_b.jpg": ".jpg",
		"https://live.staticflickr.com/65535/123_abc_o.tif": ".tif",
		"https://x/123_abc_o.PNG":                           ".png",
		"https://x/123_abc_b.jpg?size=1":                    ".jpg",
		"https://x/noext":                                   ".jpg",
	}
	for u, want := range cases {
		if got := extFromURL(u); got != want {
			t.Errorf("extFromURL(%q) = %q; want %q", u, got, want)
		}
	}
}

func TestResolveArchiveRoot(t *testing.T) {
	t.Setenv("IMAGE_ARCHIVE_DIR", "/from/env")
	if got := resolveArchiveRoot("/from/flag"); got != "/from/flag" {
		t.Errorf("flag should win, got %q", got)
	}
	if got := resolveArchiveRoot(""); got != "/from/env" {
		t.Errorf("env should be used, got %q", got)
	}
	t.Setenv("IMAGE_ARCHIVE_DIR", "")
	if got := resolveArchiveRoot(""); got != "./archive" {
		t.Errorf("default should be ./archive, got %q", got)
	}
}

// Flickr can answer a request for the original with a 1024px image and a 200.
func TestDownloadRejectsSmallerImage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var b bytes.Buffer
		png.Encode(&b, image.NewGray(image.Rect(0, 0, 20, 30)))
		w.Write(b.Bytes())
	}))
	defer srv.Close()
	dir := t.TempDir()
	dst := filepath.Join(dir, "o.png")
	if _, _, err := downloadFile(srv.Client(), srv.URL, dst, 40, nil); !errors.Is(err, errImageTooSmall) {
		t.Errorf("縮圖應該被拒絕，err = %v", err)
	}
	if calls != 1 {
		t.Errorf("同樣的縮圖重試了 %d 次", calls)
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Errorf("被拒絕的檔案留在磁碟上: %v", files)
	}
	// 直幅與橫幅都看長邊
	if _, skipped, err := downloadFile(srv.Client(), srv.URL, dst, 30, nil); err != nil || skipped {
		t.Errorf("尺寸正確卻失敗: %v", err)
	}
	if _, skipped, err := downloadFile(srv.Client(), srv.URL, dst, 30, nil); err != nil || !skipped {
		t.Errorf("已存在且正確的檔案應該略過: skipped=%v err=%v", skipped, err)
	}
	// Flickr 的尺寸有捨入誤差：宣稱 800、實際 799
	b := &bytes.Buffer{}
	png.Encode(b, image.NewGray(image.Rect(0, 0, 799, 530)))
	near := filepath.Join(dir, "c.png")
	os.WriteFile(near, b.Bytes(), 0o600)
	if err := checkLongSide(near, 800); err != nil {
		t.Errorf("差 1 像素不該被拒絕: %v", err)
	}
	// 以前誤存的縮圖不能被當成已完成
	if _, skipped, _ := downloadFile(srv.Client(), srv.URL, dst, 40, nil); skipped {
		t.Error("既有的縮圖被當成原圖略過")
	}
}
