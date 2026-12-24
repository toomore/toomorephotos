package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

const syncRatePerSec = 2

// runSync brings the DB in line with Flickr: every public photo is refreshed,
// and photos that are no longer public are removed. When more than maxRemove
// would go, none are, because that looks more like a problem at Flickr than
// like housekeeping.
func runSync(ctx context.Context, app *App, interval time.Duration, maxRemove int) error {
	if app.DB == nil {
		return errors.New("sync 需要 DATABASE_URL，請設定環境變數")
	}
	listed, err := app.API.publicPhotoIDs(ctx, app.UserID)
	if err != nil {
		return fmt.Errorf("sync: 取得照片清單失敗: %w", err)
	}
	stored, err := app.DB.PhotoIDs(ctx, app.UserID)
	if err != nil {
		return fmt.Errorf("sync: 讀取 DB 失敗: %w", err)
	}
	// Missing from the list is not proof that a photo is gone, so stored photos
	// are looked up one by one like the rest.
	seen := make(map[string]bool, len(listed))
	var ids []string
	for _, id := range append(listed, stored...) {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	inDB := make(map[string]bool, len(stored))
	for _, id := range stored {
		inDB[id] = true
	}
	log.Printf("Sync: Flickr 公開 %d 張，DB %d 張，共檢查 %d 張", len(listed), len(stored), len(ids))

	rate := time.NewTicker(interval)
	defer rate.Stop()

	okCount, failCount := 0, 0
	var gone []string
	for i, id := range ids {
		<-rate.C
		switch err := syncPhoto(ctx, app, id); {
		case err == nil:
			okCount++
		case errors.Is(err, errPhotoGone):
			if inDB[id] {
				gone = append(gone, id)
			}
		default:
			log.Printf("Sync: 跳過 %s: %v", id, err)
			failCount++
		}
		if (i+1)%50 == 0 {
			log.Printf("Sync: 進度 %d/%d", i+1, len(ids))
		}
	}
	log.Printf("Sync: 更新 %d 張，失敗 %d 張，已不公開 %d 張", okCount, failCount, len(gone))
	if len(gone) > maxRemove {
		return fmt.Errorf("sync: 有 %d 張已不公開，超過上限 %d，這次一張都不移除；確認無誤後以 -sync-max-remove 提高上限: %v", len(gone), maxRemove, gone)
	}
	return removePhotos(ctx, app, gone)
}

func syncPhoto(ctx context.Context, app *App, id string) error {
	info, err := app.API.photoInfo(ctx, id)
	if err != nil {
		return err
	}
	if info.Photo.Owner.Nsid != app.UserID {
		return fmt.Errorf("擁有者不是 FLICKRUSER")
	}
	width, height, err := app.API.photoSize(ctx, id)
	if err != nil {
		// UpsertPhoto keeps the stored size when given none.
		log.Printf("Sync: %s 取不到尺寸，沿用原值: %v", id, err)
	}
	return app.DB.UpsertPhoto(ctx, id, info, width, height)
}

// removePhotos drops photos from the DB and from the cached lists. The running
// site follows when its catalog refreshes.
func removePhotos(ctx context.Context, app *App, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := app.DB.DeletePhotos(ctx, ids); err != nil {
		return fmt.Errorf("sync: 移除照片失敗: %w", err)
	}
	keys := []string{"sitemap", "feed"}
	for _, id := range ids {
		keys = append(keys, "photo:"+id, "photosizes:"+id, "related:"+id)
	}
	if err := app.Cache.Delete(ctx, keys...); err != nil {
		log.Println("Sync: 清除快取失敗:", err)
	}
	// Copies outside this process have to be purged by hand.
	for _, id := range ids {
		log.Printf("Sync: 已移除 https://photos.toomore.net/p/%s（Cloudflare 與 nginx 的快取需另外清除）", id)
	}
	return nil
}
