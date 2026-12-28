# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## 專案概述

Toomore Photos（https://photos.toomore.net）是一個以 Go 開發的 Flickr 照片展示網站。照片 metadata 可以存在本地 PostgreSQL，讀取時 DB 優先、缺資料才回頭打 Flickr API。支援 RSS/Atom feeds、sitemap、瀏覽計數。

## 環境設定

### 必要環境變數

| 變數 | 說明 |
|------|------|
| `FLICKRAPIKEY` | Flickr API Key |
| `FLICKRUSER` | Flickr User NSID。照片頁會比對擁有者，非此 User 的照片回 404 |

### 選用環境變數

| 變數 | 說明 |
|------|------|
| `REDIS_URL` | 設定時用 Redis 快取（重啟後保留），未設定則用記憶體快取 |
| `DATABASE_URL` | 設定時啟用本地 PostgreSQL；未設定則只用 Flickr + 快取，且不記錄瀏覽數 |
| `MAPBOX_ACCESS_TOKEN` | 有設定時，有地理位置的照片會顯示靜態地圖 |
| `IMAGE_ARCHIVE_DIR` | `-archive-images` 的存檔根目錄，預設 `./archive` |

### Tags 檔案

- 啟動時讀取 `tags.txt`（每行一個標籤），首頁依此輪替顯示
- 此檔在 .gitignore 中，需手動建立；缺檔或內容為空會啟動失敗

## 程式架構

| 檔案 | 職責 |
|------|------|
| `main.go` | 進入點、CLI 旗標分派、路由註冊、http.Server 與 graceful shutdown |
| `app.go` | App struct、NewApp、template 函式、Flickr 併發控制、快取 TTL |
| `handlers.go` | HTTP handlers、ETag、`tagIndex`、`clientIP` |
| `flickr.go` | 照片取值：有 DB 時讀「DB → Flickr」，沒有 DB 才用快取 |
| `flickr/` | Flickr 回應的資料結構，也是 `info_json` 的格式 |
| `licenses.go` | 授權名稱對照；Flickr 連不上時網站照常啟動，背景重試 |
| `flickrapi.go` | 單張照片與清單的 API 呼叫：有逾時、不暫存、分得出「照片不存在」與「連線失敗」 |
| `feed.go` | RSS/Atom 產生與快取 |
| `catalog.go` | 記憶體內的作品索引（每 30 分鐘由 DB 更新）：標籤、前後張、相關作品 |
| `collections.go` | 標籤頁、主題總覽、網站選單，以及清單頁共用的分頁 |
| `seo.go` | 照片頁的正式網址、搜尋用標題與摘要、sitemap。`photoURL` 的跳脫規則不要改，Google 收錄的就是這個寫法 |
| `trips.go` | 依拍攝日期與縣市自動整理的旅程 |
| `gear.go` | 相機、底片、拍法的對照表與頁面（新增器材改這裡） |
| `picks.go` | 代表作，讀 `picks.list` |
| `views.go` | 瀏覽計數：beacon handler、批次收集器、排行輸出 |
| `sync.go` | `-sync`：Flickr metadata → DB，並移除已不公開的照片 |
| `audit.go` | `-audit`：DB metadata 豐富度稽核（唯讀） |
| `download.go` | `-archive-images`：把每張作品的所有尺寸與原圖下載到本地 |
| `logredact.go` | log 輸出遮蔽 Flickr 金鑰（以防請求網址出現在錯誤訊息裡） |
| `cache/` | Cache interface，Redis 與記憶體兩種實作 |
| `db/` | PostgreSQL：schema、photos CRUD、拍攝日期解析、瀏覽數 |

### 模板系統

Go html/template，base + content 組合：

所有頁面共用 `base.htm` 與 `site.css`：

- 首頁 `index.htm`、照片頁 `photo.htm`
- 照片清單（標籤、旅程、器材）`list.htm`、總覽 `cards.htm`、代表作 `picks.htm`

Template 自訂函式定義在 `app.go` 的 `newTemplateFuncs`：`isHTML`、`isAltDesc`、`isJSONContent`、`replaceHover`、`toKeywords`、`licensesName`、`licensesURL`、`iso8601`、`tagURL`、`siteNav`、`siteVersion`。

`siteVersion` 是模板與樣式的雜湊，會進 ETag 與 CSS 網址，改版後不會以 304 沿用舊版面。`base.css`、`base_photo.css` 只為了 Cloudflare 上還沒過期的舊 HTML 保留，2027-02 起可以刪除。

### HTTP Routes

| 路徑 | 說明 |
|------|------|
| `/` | 首頁，依 tag 輪替。`?t=N` 指定第幾個 tag |
| `/p/{photoid}` | 照片詳細頁 |
| `/t/`、`/t/{標籤}` | 主題總覽、標籤頁（`?page=N`）。逗號表示同時具備，如 `/t/agfa,japan` |
| `/trips/`、`/trips/{日期-縣市}` | 旅程 |
| `/gear/`、`/gear/{slug}` | 相機、底片、拍法 |
| `/picks/` | 代表作，`picks.list` 沒有照片時回 404 |
| `/sitemap/` | XML sitemap |
| `/rss`、`/atom` | Feeds（最近 100 張） |
| `/v?p={photoid}` | 瀏覽計數 beacon（POST，回 204） |
| `/health` | Health check |
| `/fr` | Feed 追蹤像素（回 404，只為了留下 log） |

靜態檔透過 `serveSingle()` 提供，帶內容 MD5 的 ETag。

**注意**：`/f/...`（圖片）與 `/maps/...`（地圖）**不是 Go 處理的**，由前面的 nginx 反向代理到 Flickr 與 Mapbox。模板裡的圖片網址格式必須對得上 nginx 的 `location ~ /f/(b|q|m)/farm/server/secret/id.jpg`，否則會落到 Go，得到 404 頁面。

### 併發控制

`maxConcurrentFlickr = 4`（app.go）：所有會打 Flickr API 的路徑共用一個號誌加 singleflight。2026-07-30 與 08-03 兩次爬蟲暴衝時，沒有上限的 fan-out 讓記憶體漲到 1.4 GB 並拖垮整台主機，才加上這個限制。related photos 屬裝飾性資訊，取不到號誌就略過，頁面照常渲染。

### 快取

| 項目 | TTL |
|------|-----|
| 照片 info | 30 天（只在沒有 DB 時使用） |
| 不存在或不屬於本站的照片 id | 10 分鐘 |
| 照片尺寸 | 365 天 |
| 相關作品 | 24 小時 |
| 首頁 tag 搜尋 | 10 分鐘 |
| Sitemap / feeds | 30 分鐘 |
| 瀏覽去重 | 24 小時 |

ETag：首頁基於 tag 與日期，照片頁基於標題與描述的 MD5，靜態檔基於內容 MD5。照片頁另外送 `Cache-Control: max-age=600`。

### 資料庫

- `photos`：photo_id、info_json (JSONB)、width、height、taken_real、fetched_at
- `photo_tags`：photo_id、tag
- `photo_views`：photo_id、day、views

`InitSchema` 在啟動時執行 `db/schema.sql`（全部 `IF NOT EXISTS`）。

### 瀏覽計數

照片頁的主圖載入且分頁可見後，以 `navigator.sendBeacon` 打 `POST /v?p={id}`，`viewCollector` 批次累加後寫入 `photo_views`。計數放在瀏覽器而非 handler，是因為 Cloudflare 會直接用快取回應大部分照片頁，那些請求不會到達後端。會濾掉爬蟲 UA、prefetch、Do Not Track，以及同一訪客當天對同一張照片的重複載入（位址加鹽雜湊，不存原始 IP）。等主圖載入，是為了排除偽裝成一般瀏覽器、但不載圖的爬蟲。

## 常用指令

```bash
go build -v ./          # 或 make build
go test ./...           # 全部測試
gofmt -l .              # 格式檢查

# 需要真實 PostgreSQL 的 SQL 測試
docker run --rm -d -p 15432:5432 -e POSTGRES_PASSWORD=x --name pgtest postgres:17-alpine
TEST_DATABASE_URL='postgres://postgres:x@127.0.0.1:15432/postgres?sslmode=disable' go test -p 1 . ./db/   # -p 1：兩個 package 共用同一個資料庫
```

### CLI 旗標

| 指令 | 說明 |
|------|------|
| `./toomorephotos -p :8081` | 指定 port（預設 :8080） |
| `./toomorephotos -sync` | 從 Flickr 同步 metadata 至 DB 後退出 |
| `./toomorephotos -audit` | DB metadata 豐富度稽核（唯讀）後退出 |
| `./toomorephotos -backfill-dates` | 從描述解析拍攝日期回填 `taken_real` 後退出 |
| `./toomorephotos -archive-images` | 下載所有尺寸與原圖到本地存檔後退出 |
| `./toomorephotos -views` | 列出瀏覽排行後退出（`-views-days`、`-views-top`） |

`-archive-images` 會比對圖檔與 Flickr 宣稱的尺寸，太小就算失敗、不存檔：2026-12 起未登入時要求原圖，拿到的是 1024px 縮圖。另有 `-archive-dir`、`-limit`、`-photo-id`、`-skip-original`、`-only-original`、`-skip-xlarge`、`-dl-rate`。

### CSS/JS 壓縮

```bash
go install github.com/tdewolff/minify/v2/cmd/minify@latest
make minify   # site.css → site_min.css（與兩份舊樣式）
```

Docker build 會自己做這一步。

## 正式環境

```
Cloudflare → nginx (octo2026) ─┬─ /、/p/、/rss …  → Go app (natsu:9900 → 容器 8080)
                               ├─ /f/(b|q|m)/…    → farmN.staticflickr.com（有磁碟快取）
                               └─ /maps/…         → api.mapbox.com
```

- **app 跑在 natsu 的 `/srv/toomorephotos`，用 docker compose，不是 `make`**——那台沒有裝 Go
- 部署：本機 push → natsu `git pull --ff-only origin master` → `docker compose build app && docker compose up -d app`。建置前先 `docker tag toomorephotos-app toomorephotos-app:rollback-<date>`
- nginx 設定在 octo2026 的 `/etc/nginx/conf.d/photos_toomore.conf`（不在這個 repo 裡），`/p/` 與 `/f/` 有 rate limit，`/f/` 另有磁碟快取
- nginx 送來的 `X-Real-Ip` 是 Cloudflare 節點位址，真實訪客 IP 要看 `CF-Connecting-IP`
- 容器有 `mem_limit: 512m`，爆量時死的是容器而不是整台主機

## 代表作

編輯 `picks.list`（一行一張），push 後在 natsu `git pull` 並 `docker compose restart app`。必須重啟：git 會換掉檔案，掛載進容器的仍是舊的那份。滿 7 張後，首頁每日大圖改從這裡輪替。

## 注意事項

- 標籤、旅程等頁面都只讀作品索引，沒有 DB 時回 404，不會退回去打 Flickr API；否則任何人都能用假標籤觸發 API 呼叫

- 首頁照片牆是 `dailyPick` 以 (tag, 當天日期) 挑出的固定 100 張（`indexPhotoCount`），前 30 張同時用於 `rel="prefetch"`。同一天同一個 tag 的結果是確定性的，ETag 與 Cloudflare 的 HTML 快取才不會說謊
- Feed 輸出最近 100 張
- 所有 log 輸出到 stdout/stderr，並經 `redactWriter` 遮蔽金鑰
- `-sync` 應只從單一 instance 執行。Flickr 明確回覆照片不存在（code 1、2）才會移除；超過 `-sync-max-remove`（預設 20）張時一張都不移除。移除後網站約 30 至 60 分鐘內跟上，但 Cloudflare 與 octo2026 nginx 的快取（含圖片）要另外清除
- `flickr/types.go` 的 `PhotosGetInfo` 也是 `photos.info_json` 的格式，JSON 欄位名稱不能改
