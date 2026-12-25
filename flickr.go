package main

import (
	"bufio"
	"context"
	"errors"
	"log"
	"math/rand"
	"os"
	"strings"
	"time"

	"github.com/toomore/toomorephotos/flickr"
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

// searchFlickr is the fallback for when the DB cannot answer. A failure is an
// empty list, which callers cache only briefly.
func (a *App) searchFlickr(tags, mode string) []flickr.Photo {
	photos, err := a.API.search(context.Background(), a.UserID, tags, mode)
	if err != nil {
		log.Println("search:", err)
	}
	return photos
}

// cacheTTLFor shortens the TTL of an empty answer so a single Flickr failure
// cannot keep a page blank for the full caching period.
func cacheTTLFor(n int, full time.Duration) time.Duration {
	if n == 0 {
		return emptyCacheTTL
	}
	return full
}

func (a *App) getCachedFromSearch(tag string) []flickr.Photo {
	ctx := context.Background()
	key := "index:" + tag
	var result []flickr.Photo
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
			return []flickr.Photo(nil), nil
		}
		defer a.releaseFlickr()
		photos := a.searchFlickr(tag, "all")
		_ = a.Cache.Set(ctx, key, photos, cacheTTLFor(len(photos), a.IndexCacheTTL))
		return photos, nil
	})
	result, _ = v.([]flickr.Photo)
	return result
}

// getCachedPhotosGetInfo returns a photo's metadata; check Common.Stat. With a
// database that is the only store: a cache in front of it kept showing old
// titles, and removed photos, for up to 30 days after a sync.
func (a *App) getCachedPhotosGetInfo(photoID string) flickr.PhotosGetInfo {
	ctx := context.Background()
	key := "photo:" + photoID
	var info flickr.PhotosGetInfo
	if a.DB != nil {
		dbInfo, _, _, ok, err := a.DB.GetPhoto(ctx, photoID)
		if err != nil {
			log.Println("photo info:", err)
		}
		if ok && dbInfo.Common.Stat == "ok" {
			return dbInfo
		}
	} else if ok, _ := a.Cache.Get(ctx, key, &info); ok {
		return info
	}
	missKey := "photomiss:" + photoID
	var miss bool
	if ok, _ := a.Cache.Get(ctx, missKey, &miss); ok {
		return flickr.PhotosGetInfo{}
	}
	v, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return flickr.PhotosGetInfo{}, nil
		}
		fetched, err := a.API.photoInfo(ctx, photoID)
		// Released before the nested sizes lookup below, which takes a slot of
		// its own — holding two at once could stall every slot.
		a.releaseFlickr()
		// Anyone can request /p/{id} with an id from another Flickr account.
		// The handler answers 404, but storing the photo here would still put it
		// on the wall, in the sitemap and in the feeds.
		if errors.Is(err, errPhotoGone) || err == nil && fetched.Photo.Owner.Nsid != a.UserID {
			_ = a.Cache.Set(ctx, missKey, true, photoMissTTL)
			return flickr.PhotosGetInfo{}, nil
		}
		if err != nil {
			log.Println("photo info:", photoID, err)
			return flickr.PhotosGetInfo{}, nil
		}
		if a.DB == nil {
			_ = a.Cache.Set(ctx, key, fetched, a.PhotoCacheTTL)
			return fetched, nil
		}
		w, h, _ := a.getCachedPhotosGetSizes(photoID)
		if err := a.DB.UpsertPhoto(ctx, photoID, fetched, w, h); err != nil {
			log.Println("photo info: 寫入 DB 失敗", photoID, err)
		}
		return fetched, nil
	})
	info, _ = v.(flickr.PhotosGetInfo)
	return info
}

type photoSizesVal struct {
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

// getCachedPhotosGetSizes returns width and height for the Large (1024) size.
// ok is false when the API fails or offers no usable size.
func (a *App) getCachedPhotosGetSizes(photoID string) (width, height int64, ok bool) {
	ctx := context.Background()
	if a.DB != nil {
		if _, w, h, found, _ := a.DB.GetPhoto(ctx, photoID); found && w > 0 && h > 0 {
			return w, h, true
		}
	}
	key := "photosizes:" + photoID
	var v photoSizesVal
	if found, _ := a.Cache.Get(ctx, key, &v); found && v.Width > 0 && v.Height > 0 {
		return v.Width, v.Height, true
	}
	res, _, _ := a.flight.Do(key, func() (interface{}, error) {
		if !a.acquireFlickr(defaultFlickrWait) {
			return photoSizesVal{}, nil
		}
		defer a.releaseFlickr()
		w, h, err := a.API.photoSize(ctx, photoID)
		if err != nil {
			return photoSizesVal{}, nil
		}
		val := photoSizesVal{Width: w, Height: h}
		_ = a.Cache.Set(ctx, key, val, a.PhotoSizesCacheTTL)
		return val, nil
	})
	if got, _ := res.(photoSizesVal); got.Width > 0 && got.Height > 0 {
		return got.Width, got.Height, true
	}
	return 0, 0, false
}

func (a *App) getRelatedPhotos(photoID string, tagRaws []string) []flickr.Photo {
	if len(tagRaws) == 0 {
		return nil
	}
	const maxRelated = 12
	const sameTagLimit = 8
	const otherTagLimit = 4

	// 1. Same-tag results
	var sameTag []flickr.Photo
	for _, p := range a.searchFlickr(strings.Join(tagRaws, ","), "any") {
		if p.ID != photoID {
			sameTag = append(sameTag, p)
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

	var otherTag []flickr.Photo
	if len(otherTags) > 0 {
		var h uint32
		for _, c := range photoID {
			h = h*31 + uint32(c)
		}
		pickTag := otherTags[int(h)%len(otherTags)]
		seen := make(map[string]bool)
		for _, p := range sameTag {
			seen[p.ID] = true
		}
		for _, p := range a.searchFlickr(pickTag, "all") {
			if p.ID != photoID && !seen[p.ID] {
				otherTag = append(otherTag, p)
				seen[p.ID] = true
				if len(otherTag) >= otherTagLimit {
					break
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

func (a *App) getCachedRelatedPhotos(photoID string, tagRaws []string) []flickr.Photo {
	ctx := context.Background()
	key := "related:" + photoID
	var result []flickr.Photo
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
			return []flickr.Photo(nil), nil
		}
		defer a.releaseFlickr()
		photos := a.getRelatedPhotos(photoID, tagRaws)
		_ = a.Cache.Set(ctx, key, photos, cacheTTLFor(len(photos), a.RelatedPhotosCacheTTL))
		return photos, nil
	})
	result, _ = v.([]flickr.Photo)
	return result
}

func (a *App) getCachedAllPhotos() []flickr.Photo {
	ctx := context.Background()
	key := "sitemap"
	var result []flickr.Photo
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
			return []flickr.Photo(nil), nil
		}
		defer a.releaseFlickr()
		photos := a.searchFlickr("", "")
		_ = a.Cache.Set(ctx, key, photos, cacheTTLFor(len(photos), a.SitemapCacheTTL))
		return photos, nil
	})
	result, _ = v.([]flickr.Photo)
	return result
}
