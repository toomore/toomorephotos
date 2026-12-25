package main

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	// tripMaxGap is how many days may pass without a dated photo before the
	// next one starts a new journey.
	tripMaxGap = 3
	// tripMinPhotos keeps stray shots from becoming a trip of their own.
	tripMinPhotos = 5
)

// Trip is the part of one journey spent in one region, e.g. Fukuoka in the
// autumn of 2015.
type Trip struct {
	Slug, Region, Country string
	Start, End            time.Time
	photos                []*catPhoto // by day, then upload order
}

// placeNames evens out the names Flickr returned over the years, and merges
// districts that are too small to be a destination.
var placeNames = map[string][2]string{ // "country/region" -> country, region
	"Japan/Tokyo":        {"日本", "東京都"},
	"臺灣/Taiwan Province": {"臺灣", "臺灣"},
	"Taiwan/Taiwan":      {"臺灣", "臺灣"},
}

func placeOf(p *catPhoto) (country, region string) {
	if n, ok := placeNames[p.Country+"/"+p.Region]; ok {
		return n[0], n[1]
	}
	switch p.Country {
	case "Guam":
		return "關島", "關島"
	case "香港":
		return "香港", "香港"
	}
	return p.Country, cmp.Or(p.Region, p.Country)
}

// buildTrips groups the dated photos into trips, newest first.
func (c *Catalog) buildTrips() {
	var dated []*catPhoto
	for _, p := range c.photos {
		if p.Taken != nil {
			dated = append(dated, p)
		}
	}
	slices.SortStableFunc(dated, func(a, b *catPhoto) int { return a.Taken.Compare(*b.Taken) })

	// A photo without coordinates was most likely taken where the rest of that
	// day was.
	type place struct{ country, region string }
	perDay := make(map[time.Time]map[place]int)
	for _, p := range dated {
		if country, region := placeOf(p); region != "" {
			if perDay[*p.Taken] == nil {
				perDay[*p.Taken] = make(map[place]int)
			}
			perDay[*p.Taken][place{country, region}]++
		}
	}
	usual := func(day time.Time) (best place) {
		for pl, n := range perDay[day] {
			if m := perDay[day][best]; n > m || n == m && pl.region < best.region {
				best = pl
			}
		}
		return best
	}

	open := make(map[place]*Trip)
	var last time.Time
	for _, p := range dated {
		if p.Taken.Sub(last) > (tripMaxGap+1)*24*time.Hour {
			clear(open)
		}
		last = *p.Taken
		country, region := placeOf(p)
		pl := place{country, region}
		if region == "" {
			if pl = usual(*p.Taken); pl.region == "" {
				continue
			}
		}
		t := open[pl]
		if t == nil {
			t = &Trip{Region: pl.region, Country: pl.country, Start: *p.Taken}
			open[pl] = t
			c.trips = append(c.trips, t)
		}
		t.End = *p.Taken
		t.photos = append(t.photos, p)
	}

	c.trips = slices.DeleteFunc(c.trips, func(t *Trip) bool { return len(t.photos) < tripMinPhotos })
	slices.SortStableFunc(c.trips, func(a, b *Trip) int { return b.Start.Compare(a.Start) })
	c.tripBySlug = make(map[string]*Trip, len(c.trips))
	for _, t := range c.trips {
		t.Slug = t.Start.Format(time.DateOnly) + "-" + t.Region
		c.tripBySlug[t.Slug] = t
		for _, p := range t.photos {
			p.trip = t
		}
	}
}

func (t *Trip) URL() string { return "/trips/" + url.PathEscape(t.Slug) }

func (t *Trip) Count() int { return len(t.photos) }

// Title is "2015 年 9 月，福岡県".
func (t *Trip) Title() string {
	return fmt.Sprintf("%d 年 %d 月，%s", t.Start.Year(), t.Start.Month(), t.Region)
}

// Dates is the span without the parts the start and end share.
func (t *Trip) Dates() string {
	const md = "1 月 2 日"
	switch {
	case t.Start.Equal(t.End):
		return t.Start.Format(md)
	case t.Start.Year() != t.End.Year():
		return t.Start.Format("2006 年 "+md) + "至 " + t.End.Format("2006 年 "+md)
	case t.Start.Month() != t.End.Month():
		return t.Start.Format(md) + "至 " + t.End.Format(md)
	}
	return t.Start.Format(md) + "至 " + t.End.Format("2 日")
}

func (t *Trip) tiles() []tile {
	out := make([]tile, len(t.photos))
	for i, p := range t.photos {
		out[i] = p.tile
	}
	return out
}

// tripIndex serves /trips/: every trip as a card, grouped by year.
func (a *App) tripIndex(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	c := a.catalog()
	if c == nil {
		a.notFound(w, r)
		return
	}
	data := cardPage{Title: "旅程", URL: "/trips/", Intro: "依拍攝日期與地點整理。只收錄說明裡寫了日期的照片。"}
	year := 0
	for _, t := range c.trips {
		if t.Start.Year() != year {
			year = t.Start.Year()
			data.Sections = append(data.Sections, cardSection{Heading: fmt.Sprintf("%d 年", year)})
		}
		s := &data.Sections[len(data.Sections)-1]
		s.Cards = append(s.Cards, card{
			Title: t.Region, Note: fmt.Sprintf("%s · %d 張", t.Dates(), len(t.photos)),
			URL: t.URL(), Cover: c.cover(t.tiles(), nil),
		})
	}
	// The newest trip can be a handful of photos; the largest shows more.
	if len(c.trips) > 0 {
		best := slices.MaxFunc(c.trips, func(a, b *Trip) int { return cmp.Compare(len(a.photos), len(b.photos)) })
		data.Image = c.cover(best.tiles(), nil)
	}
	a.render(w, a.TplCards, data)
}

// trip serves /trips/{slug}: one trip in shooting order, a heading per day.
func (a *App) trip(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	var t *Trip
	c := a.catalog()
	if c != nil {
		t = c.tripBySlug[r.PathValue("slug")]
	}
	if t == nil {
		a.notFound(w, r)
		return
	}
	data := listPage{Title: t.Title(), Intro: strings.TrimSpace(t.Dates()), URL: t.URL(), Total: len(t.photos), Image: c.cover(t.tiles(), nil)}
	var day time.Time
	for _, p := range t.photos {
		if !p.Taken.Equal(day) {
			day = *p.Taken
			data.Sections = append(data.Sections, listSection{Heading: day.Format("1 月 2 日")})
		}
		s := &data.Sections[len(data.Sections)-1]
		s.Photos = append(s.Photos, p.tile)
	}
	if len(data.Sections) == 1 {
		data.Sections[0].Heading = ""
	}
	a.render(w, a.TplList, data)
}
