package db

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"

	"github.com/jackc/pgx/v5"
	"github.com/toomore/lazyflickrgo/jsonstruct"
)

// ownerIs1 keeps every list limited to one Flickr account, whatever rows the
// table holds. It expects the owner's NSID as $1.
const ownerIs1 = `info_json->'photo'->'owner'->>'nsid' = $1`

const orderByPosted = `ORDER BY (info_json->'photo'->'dates'->>'posted')::bigint DESC NULLS LAST`

// GetPhoto returns PhotosGetInfo, width, height for a photo. ok is false if not
// found; err is set only when the database could not answer.
func (d *DB) GetPhoto(ctx context.Context, photoID string) (info jsonstruct.PhotosGetInfo, width, height int64, ok bool, err error) {
	if d == nil || d.pool == nil {
		return jsonstruct.PhotosGetInfo{}, 0, 0, false, nil
	}
	var infoJSON []byte
	err = d.pool.QueryRow(ctx,
		`SELECT info_json, width, height FROM photos WHERE photo_id = $1`,
		photoID,
	).Scan(&infoJSON, &width, &height)
	if errors.Is(err, pgx.ErrNoRows) {
		return jsonstruct.PhotosGetInfo{}, 0, 0, false, nil
	}
	if err != nil {
		return jsonstruct.PhotosGetInfo{}, 0, 0, false, err
	}
	if err := json.Unmarshal(infoJSON, &info); err != nil {
		return jsonstruct.PhotosGetInfo{}, 0, 0, false, err
	}
	return info, width, height, true, nil
}

// UpsertPhoto inserts or updates a photo and its tags in one transaction, so
// readers never see a photo with only some of its tags. A zero size means
// unknown and leaves the stored one alone.
func (d *DB) UpsertPhoto(ctx context.Context, photoID string, info jsonstruct.PhotosGetInfo, width, height int64) error {
	if d == nil || d.pool == nil {
		return nil
	}
	infoJSON, err := json.Marshal(info)
	if err != nil {
		return err
	}
	var takenReal interface{} // NULL when no date is parseable from the description
	if tr := ExtractTakenReal(info.Photo.Description.Content); tr != "" {
		takenReal = tr
	}
	tags := []string{} // not nil: NULL would match nothing in unnest
	for _, t := range info.Photo.Tags.Tag {
		if t.Raw != "" {
			tags = append(tags, t.Raw)
		}
	}
	return pgx.BeginFunc(ctx, d.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO photos (photo_id, info_json, width, height, taken_real, fetched_at)
			 VALUES ($1, $2, $3, $4, $5, NOW())
			 ON CONFLICT (photo_id) DO UPDATE SET
			   info_json = EXCLUDED.info_json,
			   width = CASE WHEN EXCLUDED.width > 0 AND EXCLUDED.height > 0 THEN EXCLUDED.width ELSE photos.width END,
			   height = CASE WHEN EXCLUDED.width > 0 AND EXCLUDED.height > 0 THEN EXCLUDED.height ELSE photos.height END,
			   taken_real = EXCLUDED.taken_real,
			   fetched_at = NOW()`,
			photoID, infoJSON, width, height, takenReal,
		); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM photo_tags WHERE photo_id = $1`, photoID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO photo_tags (photo_id, tag) SELECT $1, unnest($2::text[]) ON CONFLICT DO NOTHING`,
			photoID, tags)
		return err
	})
}

// PhotoIDs returns the ids of all of the owner's photos.
func (d *DB) PhotoIDs(ctx context.Context, ownerID string) ([]string, error) {
	rows, err := d.pool.Query(ctx, `SELECT photo_id FROM photos WHERE `+ownerIs1+` ORDER BY photo_id`, ownerID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// DeletePhotos removes photos and, by cascade, their tags. View counts stay.
func (d *DB) DeletePhotos(ctx context.Context, ids []string) error {
	_, err := d.pool.Exec(ctx, `DELETE FROM photos WHERE photo_id = ANY($1)`, ids)
	return err
}

// BackfillTakenReal re-derives taken_real for every stored photo from its
// description text. Returns the number of photos that got a date and the total
// processed. Safe to re-run; existing values are overwritten.
func (d *DB) BackfillTakenReal(ctx context.Context) (withDate, total int, err error) {
	if d == nil || d.pool == nil {
		return 0, 0, nil
	}
	rows, err := d.pool.Query(ctx,
		`SELECT photo_id, info_json->'photo'->'description'->>'_content' FROM photos`)
	if err != nil {
		return 0, 0, err
	}
	type rec struct {
		id   string
		desc string
	}
	var recs []rec
	for rows.Next() {
		var id string
		var desc *string // description content may be SQL NULL
		if err := rows.Scan(&id, &desc); err != nil {
			rows.Close()
			return 0, 0, err
		}
		s := ""
		if desc != nil {
			s = *desc
		}
		recs = append(recs, rec{id: id, desc: s})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}

	for _, r := range recs {
		total++
		var arg interface{}
		if tr := ExtractTakenReal(r.desc); tr != "" {
			arg = tr
			withDate++
		}
		if _, err := d.pool.Exec(ctx,
			`UPDATE photos SET taken_real = $1 WHERE photo_id = $2`, arg, r.id); err != nil {
			return withDate, total, err
		}
	}
	return withDate, total, nil
}

// photoInfoToPhoto converts PhotosGetInfo.Photo to jsonstruct.Photo for list display.
func photoInfoToPhoto(info *jsonstruct.PhotosGetInfo) jsonstruct.Photo {
	p := info.Photo
	return jsonstruct.Photo{
		ID:       p.ID,
		Owner:    p.Owner.Nsid,
		Title:    p.Title.Content,
		Secret:   p.Secret,
		Server:   p.Server,
		Farm:     p.Farm,
		Ispublic: 1, // PhotosGetInfo may not have this; assume public
	}
}

// GetPhotosByTag returns the owner's photos with the given tag, ordered by date-posted-desc.
func (d *DB) GetPhotosByTag(ctx context.Context, ownerID, tag string) ([]jsonstruct.Photo, error) {
	if d == nil || d.pool == nil {
		return nil, nil
	}
	// Case-insensitive on purpose: photo_tags keeps the tag exactly as typed on
	// Flickr ("Tokyo"), while tags.txt is lower case, so an exact match dropped
	// most of a tag's photos (tokyo 0/675, taiwan 92/887).
	rows, err := d.pool.Query(ctx,
		`SELECT p.info_json FROM photos p
		 INNER JOIN photo_tags pt ON p.photo_id = pt.photo_id
		 WHERE p.`+ownerIs1+` AND lower(pt.tag) = lower($2) `+orderByPosted,
		ownerID, tag,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []jsonstruct.Photo
	for rows.Next() {
		var infoJSON []byte
		if err := rows.Scan(&infoJSON); err != nil {
			return nil, err
		}
		var info jsonstruct.PhotosGetInfo
		if err := json.Unmarshal(infoJSON, &info); err != nil {
			continue
		}
		result = append(result, photoInfoToPhoto(&info))
	}
	// Next also stops on a broken connection; a partial list must not pass for
	// the whole one, callers cache it.
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetAllPhotos returns all of the owner's photos ordered by date-posted-desc.
func (d *DB) GetAllPhotos(ctx context.Context, ownerID string) ([]jsonstruct.Photo, error) {
	if d == nil || d.pool == nil {
		return nil, nil
	}
	rows, err := d.pool.Query(ctx,
		`SELECT info_json FROM photos WHERE `+ownerIs1+` `+orderByPosted,
		ownerID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []jsonstruct.Photo
	for rows.Next() {
		var infoJSON []byte
		if err := rows.Scan(&infoJSON); err != nil {
			return nil, err
		}
		var info jsonstruct.PhotosGetInfo
		if err := json.Unmarshal(infoJSON, &info); err != nil {
			continue
		}
		result = append(result, photoInfoToPhoto(&info))
	}
	// Next also stops on a broken connection; a partial list must not pass for
	// the whole one, callers cache it.
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetRelatedPhotos returns related photos: same tags first, then other tags, shuffled.
func (d *DB) GetRelatedPhotos(ctx context.Context, ownerID, excludePhotoID string, tagRaws []string, allTags []string, limit int) ([]jsonstruct.Photo, error) {
	if d == nil || d.pool == nil || len(tagRaws) == 0 {
		return nil, nil
	}
	const sameTagLimit = 8
	const otherTagLimit = 4

	// 1. Same-tag results
	tagSet := make(map[string]bool)
	for _, t := range tagRaws {
		tagSet[t] = true
	}
	var sameTag []jsonstruct.Photo
	for _, tag := range tagRaws {
		photos, err := d.GetPhotosByTag(ctx, ownerID, tag)
		if err != nil {
			continue
		}
		for _, p := range photos {
			if p.ID != excludePhotoID && p.Ispublic != 0 {
				sameTag = append(sameTag, p)
			}
		}
	}
	// Dedupe by ID
	seen := make(map[string]bool)
	var deduped []jsonstruct.Photo
	for _, p := range sameTag {
		if !seen[p.ID] {
			seen[p.ID] = true
			deduped = append(deduped, p)
		}
	}
	sameTag = deduped
	rand.Shuffle(len(sameTag), func(i, j int) { sameTag[i], sameTag[j] = sameTag[j], sameTag[i] })
	if len(sameTag) > sameTagLimit {
		sameTag = sameTag[:sameTagLimit]
	}

	// 2. Other tags
	var otherTags []string
	for _, t := range allTags {
		if !tagSet[t] {
			otherTags = append(otherTags, t)
		}
	}
	var otherTag []jsonstruct.Photo
	if len(otherTags) > 0 {
		var h uint32
		for _, c := range excludePhotoID {
			h = h*31 + uint32(c)
		}
		pickTag := otherTags[int(h)%len(otherTags)]
		photos, err := d.GetPhotosByTag(ctx, ownerID, pickTag)
		if err == nil {
			for _, p := range photos {
				if p.ID != excludePhotoID && p.Ispublic != 0 && !seen[p.ID] {
					otherTag = append(otherTag, p)
					seen[p.ID] = true
					if len(otherTag) >= otherTagLimit {
						break
					}
				}
			}
		}
	}

	// 3. Merge and shuffle
	merged := append(sameTag, otherTag...)
	rand.Shuffle(len(merged), func(i, j int) { merged[i], merged[j] = merged[j], merged[i] })
	if len(merged) > limit {
		merged = merged[:limit]
	}
	return merged, nil
}
