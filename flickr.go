package main

import (
	"bufio"
	"context"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/toomore/lazyflickrgo/jsonstruct"
)

func getTags(path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var result []string
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		result = append(result, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func (a *App) fromSearch(tags string) []jsonstruct.Photo {
	args := map[string]string{
		"tags":     tags,
		"tag_mode": "all",
		"sort":     "date-posted-desc",
		"user_id":  a.UserID,
	}

	var result []jsonstruct.Photo
	for _, val := range a.Flickr.PhotosSearch(args) {
		result = append(result, val.Photos.Photo...)
	}
	return result
}

// cacheTTLFor shortens the TTL of an empty answer so a single Flickr failure
// cannot keep a page blank for the full caching period.
func cacheTTLFor(n int, full time.Duration) time.Duration {
	if n == 0 {
		return emptyCacheTTL
	}
	return full
}

func (a *App) getCachedFromSearch(tag string) []jsonstruct.Photo {
	ctx := context.Background()
	key := "index:" + tag
	var result []jsonstruct.Photo
	if ok, _ := a.Cache.Get(ctx, key, &result); ok {
		return result
	}
	if a.DB != nil {
		if photos, err := a.DB.GetPhotosByTag(ctx, a.UserID, tag); err == nil && len(photos) > 0 {
			_ = a.Cache.Set(ctx, key, photos, a.IndexCacheTTL)
			return photos
		}
	}
	v, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return []jsonstruct.Photo(nil), nil
		}
		defer a.releaseFlickr()
		photos := a.fromSearch(tag)
		_ = a.Cache.Set(ctx, key, photos, cacheTTLFor(len(photos), a.IndexCacheTTL))
		return photos, nil
	})
	result, _ = v.([]jsonstruct.Photo)
	return result
}

func (a *App) getCachedPhotosGetInfo(photoID string) jsonstruct.PhotosGetInfo {
	ctx := context.Background()
	key := "photo:" + photoID
	var info jsonstruct.PhotosGetInfo
	if ok, _ := a.Cache.Get(ctx, key, &info); ok {
		return info
	}
	if a.DB != nil {
		if dbInfo, _, _, ok := a.DB.GetPhoto(ctx, photoID); ok && dbInfo.Common.Stat == "ok" {
			_ = a.Cache.Set(ctx, key, dbInfo, a.PhotoCacheTTL)
			return dbInfo
		}
	}
	v, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return jsonstruct.PhotosGetInfo{}, nil
		}
		fetched := a.Flickr.PhotosGetInfo(photoID)
		// Released before the nested sizes lookup below, which takes a slot of
		// its own — holding two at once could stall every slot.
		a.releaseFlickr()
		// Only successes are cached: a failed lookup used to be stored for
		// PhotoCacheTTL (30 days), so one bad Flickr reply 404'd the photo for
		// a month.
		if fetched.Common.Stat != "ok" {
			return fetched, nil
		}
		// Anyone can request /p/{id} with an id from another Flickr account.
		// The handler answers 404, but storing the photo here would still put it
		// on the wall, in the sitemap and in the feeds.
		if fetched.Photo.Owner.Nsid != a.UserID {
			return fetched, nil
		}
		_ = a.Cache.Set(ctx, key, fetched, a.PhotoCacheTTL)
		if a.DB != nil {
			if w, h, ok := a.getCachedPhotosGetSizes(photoID); ok {
				_ = a.DB.UpsertPhoto(ctx, photoID, fetched, w, h)
			} else {
				_ = a.DB.UpsertPhoto(ctx, photoID, fetched, 0, 0)
			}
		}
		return fetched, nil
	})
	info, _ = v.(jsonstruct.PhotosGetInfo)
	return info
}

type photoSizesVal struct {
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// getCachedPhotosGetSizes returns width and height for the Large (1024) size.
// ok is false when the API fails or no Large/Large 1024 size is found.
func (a *App) getCachedPhotosGetSizes(photoID string) (width, height int64, ok bool) {
	ctx := context.Background()
	key := "photosizes:" + photoID
	var v photoSizesVal
	if found, _ := a.Cache.Get(ctx, key, &v); found && v.Width > 0 && v.Height > 0 {
		return v.Width, v.Height, true
	}
	if a.DB != nil {
		if _, w, h, found := a.DB.GetPhoto(ctx, photoID); found && w > 0 && h > 0 {
			_ = a.Cache.Set(ctx, key, photoSizesVal{Width: w, Height: h}, a.PhotoSizesCacheTTL)
			return w, h, true
		}
	}
	res, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return photoSizesVal{}, nil
		}
		defer a.releaseFlickr()

		sizes := a.Flickr.PhotosGetSizes(photoID)
		preferredLabels := []string{"Large", "Large 1024", "Large 1600", "Medium 800", "Medium 640"}
		for _, label := range preferredLabels {
			for _, s := range sizes.Sizes.Size {
				if s.Label == label {
					w, errW := strconv.ParseInt(string(s.Width), 10, 64)
					h, errH := strconv.ParseInt(string(s.Height), 10, 64)
					if errW == nil && errH == nil && w > 0 && h > 0 {
						val := photoSizesVal{Width: w, Height: h}
						_ = a.Cache.Set(ctx, key, val, a.PhotoSizesCacheTTL)
						return val, nil
					}
					break
				}
			}
		}
		// Fallback: use first available size with valid dimensions
		for _, s := range sizes.Sizes.Size {
			w, errW := strconv.ParseInt(string(s.Width), 10, 64)
			h, errH := strconv.ParseInt(string(s.Height), 10, 64)
			if errW == nil && errH == nil && w > 0 && h > 0 {
				val := photoSizesVal{Width: w, Height: h}
				_ = a.Cache.Set(ctx, key, val, a.PhotoSizesCacheTTL)
				return val, nil
			}
		}
		return photoSizesVal{}, nil
	})

	if got, _ := res.(photoSizesVal); got.Width > 0 && got.Height > 0 {
		return got.Width, got.Height, true
	}
	return 0, 0, false
}

func (a *App) getRelatedPhotos(photoID string, tagRaws []string) []jsonstruct.Photo {
	if len(tagRaws) == 0 {
		return nil
	}
	const maxRelated = 12
	const sameTagLimit = 8
	const otherTagLimit = 4

	// 1. Same-tag results
	args := map[string]string{
		"tags":     strings.Join(tagRaws, ","),
		"tag_mode": "any",
		"sort":     "date-posted-desc",
		"user_id":  a.UserID,
	}
	var sameTag []jsonstruct.Photo
	for _, page := range a.Flickr.PhotosSearch(args) {
		for _, p := range page.Photos.Photo {
			if p.ID != photoID && p.Ispublic != 0 {
				sameTag = append(sameTag, p)
			}
		}
	}
	rand.Shuffle(len(sameTag), func(i, j int) { sameTag[i], sameTag[j] = sameTag[j], sameTag[i] })
	if len(sameTag) > sameTagLimit {
		sameTag = sameTag[:sameTagLimit]
	}

	// 2. Other tags (from a.Tags, excluding current photo's tags)
	tagSet := make(map[string]bool)
	for _, t := range tagRaws {
		tagSet[t] = true
	}
	var otherTags []string
	for _, t := range a.Tags {
		if !tagSet[t] {
			otherTags = append(otherTags, t)
		}
	}

	var otherTag []jsonstruct.Photo
	if len(otherTags) > 0 {
		var h uint32
		for _, c := range photoID {
			h = h*31 + uint32(c)
		}
		pickTag := otherTags[int(h)%len(otherTags)]
		otherArgs := map[string]string{
			"tags":     pickTag,
			"tag_mode": "all",
			"sort":     "date-posted-desc",
			"user_id":  a.UserID,
		}
		seen := make(map[string]bool)
		for _, p := range sameTag {
			seen[p.ID] = true
		}
	pageLoop:
		for _, page := range a.Flickr.PhotosSearch(otherArgs) {
			for _, p := range page.Photos.Photo {
				if p.ID != photoID && p.Ispublic != 0 && !seen[p.ID] {
					otherTag = append(otherTag, p)
					seen[p.ID] = true
					if len(otherTag) >= otherTagLimit {
						break pageLoop
					}
				}
			}
		}
	}

	// 3. Merge and shuffle
	merged := append(sameTag, otherTag...)
	rand.Shuffle(len(merged), func(i, j int) { merged[i], merged[j] = merged[j], merged[i] })
	if len(merged) > maxRelated {
		merged = merged[:maxRelated]
	}
	return merged
}

func (a *App) getCachedRelatedPhotos(photoID string, tagRaws []string) []jsonstruct.Photo {
	ctx := context.Background()
	key := "related:" + photoID
	var result []jsonstruct.Photo
	if ok, _ := a.Cache.Get(ctx, key, &result); ok {
		return result
	}
	if a.DB != nil && len(tagRaws) > 0 {
		if photos, err := a.DB.GetRelatedPhotos(ctx, a.UserID, photoID, tagRaws, a.Tags, 12); err == nil && len(photos) > 0 {
			_ = a.Cache.Set(ctx, key, photos, a.RelatedPhotosCacheTTL)
			return photos
		}
	}
	// Related photos are decorative. Rather than let a burst of misses each
	// pull a whole tag's photo list from Flickr, give up after a short wait and
	// render the page without them.
	v, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(relatedFlickrWait) {
			return []jsonstruct.Photo(nil), nil
		}
		defer a.releaseFlickr()
		photos := a.getRelatedPhotos(photoID, tagRaws)
		_ = a.Cache.Set(ctx, key, photos, a.RelatedPhotosCacheTTL)
		return photos, nil
	})
	result, _ = v.([]jsonstruct.Photo)
	return result
}

func (a *App) allPhotos(result *[]jsonstruct.Photo) {
	args := map[string]string{
		"sort":    "date-posted-desc",
		"user_id": a.UserID,
	}

	for _, val := range a.Flickr.PhotosSearch(args) {
		*result = append(*result, val.Photos.Photo...)
	}
}

func (a *App) getCachedAllPhotos() []jsonstruct.Photo {
	ctx := context.Background()
	key := "sitemap"
	var result []jsonstruct.Photo
	if ok, _ := a.Cache.Get(ctx, key, &result); ok {
		return result
	}
	if a.DB != nil {
		if photos, err := a.DB.GetAllPhotos(ctx, a.UserID); err == nil && len(photos) > 0 {
			_ = a.Cache.Set(ctx, key, photos, a.SitemapCacheTTL)
			return photos
		}
	}
	v, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return []jsonstruct.Photo(nil), nil
		}
		defer a.releaseFlickr()
		var photos []jsonstruct.Photo
		a.allPhotos(&photos)
		_ = a.Cache.Set(ctx, key, photos, cacheTTLFor(len(photos), a.SitemapCacheTTL))
		return photos, nil
	})
	result, _ = v.([]jsonstruct.Photo)
	return result
}
