package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/toomore/toomorephotos/flickr"
)

const (
	flickrEndpoint = "https://www.flickr.com/services/rest/"
	flickrTimeout  = 15 * time.Second
	flickrMaxBody  = 8 << 20
)

// errPhotoGone means Flickr answered that the photo does not exist for the
// public: deleted, or made private. Any other error says nothing about it.
var errPhotoGone = errors.New("flickr: photo not found")

// flickrAPI calls the public, read-only methods; the key is all they need.
// Nothing is cached here, so callers always learn the current state.
type flickrAPI struct {
	key    string
	client http.Client
}

func newFlickrAPI(key string) *flickrAPI {
	return &flickrAPI{key: key, client: http.Client{Timeout: flickrTimeout}}
}

// call decodes the response of a public, unsigned method into out.
func (f *flickrAPI) call(ctx context.Context, method string, params url.Values, out any) error {
	q := url.Values{"method": {method}, "api_key": {f.key}, "format": {"json"}, "nojsoncallback": {"1"}}
	for k, v := range params {
		q[k] = v
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, flickrEndpoint+"?"+q.Encode(), nil)
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	resp, err := f.client.Do(req)
	if err != nil {
		// A url.Error spells out the request URL, key included.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("%s: %w", method, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, flickrMaxBody))
	if err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	var status struct {
		Stat    string `json:"stat"`
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &status); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if status.Stat != "ok" {
		// 1: photo not found (also what a private photo gives), 2: permission
		// denied. Codes from 95 up are about the key or the service.
		if status.Stat == "fail" && (status.Code == 1 || status.Code == 2) {
			return errPhotoGone
		}
		return fmt.Errorf("%s: stat=%q code=%d %s", method, status.Stat, status.Code, status.Message)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	return nil
}

func (f *flickrAPI) photoInfo(ctx context.Context, id string) (flickr.PhotosGetInfo, error) {
	var info flickr.PhotosGetInfo
	err := f.call(ctx, "flickr.photos.getInfo", url.Values{"photo_id": {id}}, &info)
	return info, err
}

func (f *flickrAPI) photoSizes(ctx context.Context, id string) (flickr.PhotoSizes, error) {
	var sizes flickr.PhotoSizes
	err := f.call(ctx, "flickr.photos.getSizes", url.Values{"photo_id": {id}}, &sizes)
	return sizes, err
}

// photoSize returns the dimensions of the 1024px image the pages show, or of
// the closest available size.
func (f *flickrAPI) photoSize(ctx context.Context, id string) (width, height int64, err error) {
	sizes, err := f.photoSizes(ctx, id)
	if err != nil {
		return 0, 0, err
	}
	w, h, ok := pickSize(sizes.Sizes.Size)
	if !ok {
		return 0, 0, errors.New("flickr.photos.getSizes: no usable size")
	}
	return w, h, nil
}

func (f *flickrAPI) licenses(ctx context.Context) ([]flickr.License, error) {
	var res flickr.PhotosLicenses
	err := f.call(ctx, "flickr.photos.licenses.getInfo", nil, &res)
	return res.Licenses.License, err
}

func pickSize(sizes []flickr.PhotoSize) (width, height int64, ok bool) {
	parse := func(s flickr.PhotoSize) (int64, int64, bool) {
		w, errW := strconv.ParseInt(string(s.Width), 10, 64)
		h, errH := strconv.ParseInt(string(s.Height), 10, 64)
		return w, h, errW == nil && errH == nil && w > 0 && h > 0
	}
	for _, label := range []string{"Large", "Large 1024", "Large 1600", "Medium 800", "Medium 640"} {
		for _, s := range sizes {
			if s.Label == label {
				if w, h, ok := parse(s); ok {
					return w, h, true
				}
			}
		}
	}
	for _, s := range sizes {
		if w, h, ok := parse(s); ok {
			return w, h, true
		}
	}
	return 0, 0, false
}

// search returns the user's public photos, newest first. tags is a comma
// separated list, matched by mode "all" or "any"; empty means every photo. It
// fails as a whole when any page does, so callers never mistake a partial list
// for a complete one.
func (f *flickrAPI) search(ctx context.Context, userID, tags, mode string) ([]flickr.Photo, error) {
	params := url.Values{"user_id": {userID}, "sort": {"date-posted-desc"}, "per_page": {"500"}}
	if tags != "" {
		params.Set("tags", tags)
		params.Set("tag_mode", mode)
	}
	var photos []flickr.Photo
	for page := 1; ; page++ {
		params.Set("page", strconv.Itoa(page))
		var res flickr.PhotosSearch
		if err := f.call(ctx, "flickr.photos.search", params, &res); err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}
		for _, p := range res.Photos.Photo {
			if p.Ispublic != 0 {
				photos = append(photos, p)
			}
		}
		if page >= res.Photos.Pages {
			return photos, nil
		}
	}
}

func (f *flickrAPI) publicPhotoIDs(ctx context.Context, userID string) ([]string, error) {
	photos, err := f.search(ctx, userID, "", "")
	if err != nil {
		return nil, err
	}
	ids := make([]string, len(photos))
	for i, p := range photos {
		ids[i] = p.ID
	}
	return ids, nil
}
