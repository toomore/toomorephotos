package main

import (
	"cmp"
	"context"
	"log"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/toomore/lazyflickrgo/jsonstruct"
	"github.com/toomore/toomorephotos/db"
)

const (
	catalogTTL         = 30 * time.Minute
	catalogLoadTimeout = 15 * time.Second

	relatedCount = 12
	// relatedSameDay leaves room for photos from other days: one roll of film
	// could otherwise fill the whole block.
	relatedSameDay = 6
)

// tile is one photo in a list.
type tile struct {
	ID, Title, Secret, Server string
	Farm, W, H                int64
}

// Ratio is width/height, falling back to the 3:2 of a 35mm frame.
func (t tile) Ratio() float64 {
	if t.W <= 0 || t.H <= 0 {
		return 1.5
	}
	return math.Round(float64(t.W)/float64(t.H)*1000) / 1000
}

type catPhoto struct {
	tile
	db.CatalogRow
	tags []string // lower case, deduplicated
	pos  int      // index in Catalog.photos
	trip *Trip    // nil when undated or too small to be a trip
}

// Catalog is an immutable snapshot of the whole collection. It is shared by
// every request, unlike the per-request photo lists behind the 2026-07 memory
// incident.
type Catalog struct {
	photos []*catPhoto // oldest upload first
	byID   map[string]*catPhoto
	byTag  map[string][]*catPhoto // key is lower case, oldest first
	names  map[string]string      // lower case tag -> most used spelling
	loaded time.Time

	trips      []*Trip // newest first
	tripBySlug map[string]*Trip
	picks      []tile
}

func newCatalog(rows []db.CatalogRow) *Catalog {
	c := &Catalog{
		byID:   make(map[string]*catPhoto, len(rows)),
		byTag:  make(map[string][]*catPhoto),
		names:  make(map[string]string),
		loaded: time.Now(),
	}
	for _, r := range rows {
		p := &catPhoto{CatalogRow: r, tile: tile{ID: r.ID, Title: r.Title, Secret: r.Secret, Server: r.Server, Farm: r.Farm, W: r.Width, H: r.Height}}
		c.photos = append(c.photos, p)
		c.byID[r.ID] = p
	}
	// A batch upload shares one timestamp, so the id breaks ties. Ids are
	// numbers of varying length: shorter means smaller.
	slices.SortFunc(c.photos, func(a, b *catPhoto) int {
		return cmp.Or(cmp.Compare(a.Posted, b.Posted), cmp.Compare(len(a.tile.ID), len(b.tile.ID)), strings.Compare(a.tile.ID, b.tile.ID))
	})
	spelling := make(map[string]map[string]int)
	for i, p := range c.photos {
		p.pos = i
		for _, raw := range p.Tags {
			t := strings.ToLower(raw)
			if spelling[t] == nil {
				spelling[t] = make(map[string]int)
			}
			spelling[t][raw]++
			if !slices.Contains(p.tags, t) {
				p.tags = append(p.tags, t)
				c.byTag[t] = append(c.byTag[t], p)
			}
		}
	}
	for t, counts := range spelling {
		best := ""
		for raw, n := range counts {
			if best == "" || n > counts[best] || n == counts[best] && raw < best {
				best = raw
			}
		}
		c.names[t] = best
	}
	c.buildTrips()
	return c
}

// catalog returns the current snapshot, or nil without a usable database. A
// stale snapshot is served while its replacement loads in the background.
func (a *App) catalog() *Catalog {
	if a.DB == nil {
		return a.cat.Load()
	}
	cur := a.cat.Load()
	if cur != nil && time.Since(cur.loaded) < catalogTTL {
		return cur
	}
	done := a.flight.DoChan("catalog", func() (any, error) {
		ctx, cancel := context.WithTimeout(context.Background(), catalogLoadTimeout)
		defer cancel()
		rows, err := a.DB.CatalogRows(ctx, a.UserID)
		if err != nil {
			log.Println("catalog:", err)
			return nil, err
		}
		if len(rows) == 0 {
			return nil, nil
		}
		c := newCatalog(rows)
		c.setPicks(readPicks(picksFile))
		a.cat.Store(c)
		return nil, nil
	})
	if cur != nil {
		return cur
	}
	<-done
	return a.cat.Load()
}

// Tagged returns the photos carrying every tag in the comma separated query,
// newest first. This is the syntax tags.txt uses ("agfa,japan").
func (c *Catalog) Tagged(query string) []tile {
	want := strings.Split(strings.ToLower(query), ",")
	var out []tile
	for _, p := range slices.Backward(c.byTag[want[0]]) {
		ok := true
		for _, t := range want[1:] {
			ok = ok && slices.Contains(p.tags, t)
		}
		if ok {
			out = append(out, p.tile)
		}
	}
	return out
}

// Neighbors returns the photos uploaded right before and after id. Rolls are
// uploaded in order, so this follows the film.
func (c *Catalog) Neighbors(id string) (prev, next *tile) {
	p := c.byID[id]
	if p == nil {
		return nil, nil
	}
	if p.pos > 0 {
		prev = &c.photos[p.pos-1].tile
	}
	if p.pos < len(c.photos)-1 {
		next = &c.photos[p.pos+1].tile
	}
	return prev, next
}

// gearTagExpr matches tags about how a photo was made rather than what it
// shows. They barely count towards relatedness.
var gearTagExpr = regexp.MustCompile(`^(\d{8}-\d{4}|\d+d|\d{4}|\d+(-\d+)?mm.*|f?\d*\.?\d+|iso ?\d+|canon.*|nikon|nikkor|fm2|sigma.*|lomo.*|lc-a.*|kodak|agfa|fuji.*|films?|moviefilms|vistaplus|colorplus|ultramax|x-tra|tri-x|tmax|ektar|portra|pro|(pro)?400h|rvp50|velvia|precisa|apx|ultrafine|extreme|negative|slide|xpro|redscale|eos.*|minolta|autocord|supersampler|splitzer|kono!|kolorit|revolog|kolor|業務用|firstlomo|\d+t)$`)

// Related ranks the collection by how much each photo shares with id: rare
// subject tags count most, then the same day and the same spot.
func (c *Catalog) Related(id string) []tile {
	p := c.byID[id]
	if p == nil {
		return nil
	}
	scores := make(map[*catPhoto]float64)
	for _, t := range p.tags {
		w := math.Log(float64(len(c.photos)) / float64(len(c.byTag[t])))
		if gearTagExpr.MatchString(t) {
			w *= 0.1
		}
		for _, q := range c.byTag[t] {
			scores[q] += w
		}
	}
	type scored struct {
		p       *catPhoto
		score   float64
		sameDay bool
	}
	var list []scored
	for _, q := range c.photos {
		if q == p {
			continue
		}
		s := scored{p: q, score: scores[q]}
		if p.Taken != nil && q.Taken != nil && p.Taken.Equal(*q.Taken) {
			s.sameDay = true
			s.score += 3
		}
		if km, ok := distance(p, q); ok {
			switch {
			case km < 1:
				s.score += 3
			case km < 5:
				s.score += 2
			case km < 30:
				s.score++
			}
		}
		if s.score > 0 {
			list = append(list, s)
		}
	}
	gap := func(q *catPhoto) int { return max(q.pos-p.pos, p.pos-q.pos) }
	slices.SortFunc(list, func(x, y scored) int {
		return cmp.Or(cmp.Compare(y.score, x.score), cmp.Compare(gap(x.p), gap(y.p)), cmp.Compare(x.p.pos, y.p.pos))
	})
	var out, spare []tile
	day := 0
	for _, s := range list {
		if s.sameDay {
			if day++; day > relatedSameDay {
				spare = append(spare, s.p.tile)
				continue
			}
		}
		if out = append(out, s.p.tile); len(out) == relatedCount {
			return out
		}
	}
	return append(out, spare[:min(len(spare), relatedCount-len(out))]...)
}

// distance is the flat-earth distance in km, plenty for "same neighbourhood".
func distance(p, q *catPhoto) (float64, bool) {
	if p.Lat == 0 && p.Lon == 0 || q.Lat == 0 && q.Lon == 0 {
		return 0, false
	}
	dy := (p.Lat - q.Lat) * 111
	dx := (p.Lon - q.Lon) * 111 * math.Cos(p.Lat*math.Pi/180)
	return math.Hypot(dx, dy), true
}

// tagLabel turns a tags.txt entry into something readable: "agfa,japan" is
// shown as "AGFA × japan", with the spelling used on Flickr.
func (c *Catalog) tagLabel(query string) string {
	parts := strings.Split(query, ",")
	for i, t := range parts {
		if c != nil && c.names[strings.ToLower(t)] != "" {
			t = c.names[strings.ToLower(t)]
		}
		parts[i] = strings.ReplaceAll(t, "_", " ")
	}
	return strings.Join(parts, " × ")
}

func tagURL(tag string) string {
	return "/t/" + url.PathEscape(strings.ToLower(tag))
}

// publicTiles converts a Flickr or DB list for the templates.
func publicTiles(photos []jsonstruct.Photo) []tile {
	var out []tile
	for _, p := range photos {
		if p.Ispublic != 0 {
			out = append(out, tile{ID: p.ID, Title: p.Title, Secret: p.Secret, Server: p.Server, Farm: p.Farm})
		}
	}
	return out
}

// cover picks the landscape photo people looked at most on Flickr, so covers
// share a shape and stay the same between refreshes. used, when not nil, keeps
// one page from showing the same cover twice.
func (c *Catalog) cover(photos []tile, used map[string]bool) tile {
	var best *catPhoto
	for _, t := range photos {
		p := c.byID[t.ID]
		if p == nil || used[t.ID] {
			continue
		}
		wide := p.W > p.H
		if best == nil || wide && best.W <= best.H || wide == (best.W > best.H) && p.Views > best.Views {
			best = p
		}
	}
	if best == nil {
		if len(photos) == 0 {
			return tile{}
		}
		return photos[0]
	}
	if used != nil {
		used[best.tile.ID] = true
	}
	return best.tile
}

func sortLinks(links []link) {
	slices.SortFunc(links, func(x, y link) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Label, y.Label))
	})
}
