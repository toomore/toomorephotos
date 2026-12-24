package db

import (
	"context"
	"strconv"
	"time"
)

// CatalogRow is the slice of a photo's metadata the in-memory catalog needs.
type CatalogRow struct {
	ID, Title, Secret, Server string
	Farm, Width, Height       int64
	Posted, Views             int64
	Taken                     *time.Time // nil when the description has no date
	Lat, Lon                  float64    // 0,0 when unknown
	Country, Region           string
	Tags                      []string
}

// CatalogRows returns every photo of the owner, oldest upload first. Fields are
// picked in SQL so the full JSON documents never reach this process.
func (d *DB) CatalogRows(ctx context.Context, ownerID string) ([]CatalogRow, error) {
	if d == nil || d.pool == nil {
		return nil, nil
	}
	rows, err := d.pool.Query(ctx, `
		SELECT p.photo_id,
		       COALESCE(j->'title'->>'_content', ''),
		       COALESCE(j->>'secret', ''),
		       COALESCE(j->>'server', ''),
		       COALESCE((j->>'farm')::bigint, 0),
		       COALESCE(p.width, 0), COALESCE(p.height, 0),
		       COALESCE(j->'dates'->>'posted', ''),
		       COALESCE(j->>'views', ''),
		       p.taken_real,
		       COALESCE(j->'location'->>'latitude', ''),
		       COALESCE(j->'location'->>'longitude', ''),
		       COALESCE(j->'location'->'country'->>'_content', ''),
		       COALESCE(j->'location'->'region'->>'_content', ''),
		       COALESCE((SELECT array_agg(t.tag ORDER BY t.tag) FROM photo_tags t WHERE t.photo_id = p.photo_id), '{}')
		FROM photos p, LATERAL (SELECT p.info_json->'photo' AS j) x
		WHERE p.`+ownerIs1, ownerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []CatalogRow
	for rows.Next() {
		var r CatalogRow
		var posted, views, lat, lon string
		if err := rows.Scan(&r.ID, &r.Title, &r.Secret, &r.Server, &r.Farm, &r.Width, &r.Height,
			&posted, &views, &r.Taken, &lat, &lon, &r.Country, &r.Region, &r.Tags); err != nil {
			return nil, err
		}
		// Flickr sends numbers as strings; an unusable one is simply unknown.
		r.Posted, _ = strconv.ParseInt(posted, 10, 64)
		r.Views, _ = strconv.ParseInt(views, 10, 64)
		r.Lat, _ = strconv.ParseFloat(lat, 64)
		r.Lon, _ = strconv.ParseFloat(lon, 64)
		result = append(result, r)
	}
	return result, rows.Err()
}
