package main

import (
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
)

const (
	listPageSize = 100
	// minTagPhotos keeps one-off tags out of the tag index; their pages exist.
	minTagPhotos = 20
)

// link is a labelled entry with an optional photo count.
type link struct {
	Label, URL string
	Count      int
}

// listSection is a run of photos under an optional heading.
type listSection struct {
	Heading string
	Photos  []tile
}

// listPage is the data behind list.htm: any page that is a wall of photos.
type listPage struct {
	Title, Intro, URL string
	Total             int
	Sections          []listSection
	PrevURL, NextURL  string
	Page, Pages       int
	Image             tile // shown when the page is shared
}

// card is one entry on an overview page.
type card struct {
	Title, Note, URL string
	Cover            tile
}

type cardSection struct {
	Heading string
	Cards   []card
	Links   []link
}

// cardPage is the data behind cards.htm: an overview linking to list pages.
type cardPage struct {
	Title, Intro, URL string
	Image             tile // shown when the page is shared
	Sections          []cardSection
}

// render writes a page whose content only depends on the catalog snapshot.
func (a *App) render(w http.ResponseWriter, tpl *template.Template, data any) {
	w.Header().Set("Cache-Control", "max-age=600")
	if err := tpl.Execute(w, data); err != nil {
		log.Printf("template execute error: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
	}
}

// tag serves /t/{tag}: every photo with that tag, newest first.
func (a *App) tag(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	tag := r.PathValue("tag")
	c := a.catalog()
	// Only the catalog answers here. Falling back to a Flickr search would let
	// anyone trigger API calls with made-up tags.
	if c == nil {
		a.notFound(w, r)
		return
	}
	a.pagedList(w, r, c, c.tagLabel(strings.ToLower(tag)), tagURL(tag), c.Tagged(tag))
}

// pagedList renders one ?page= of photos, or 404 when there is no such page.
func (a *App) pagedList(w http.ResponseWriter, r *http.Request, c *Catalog, title, base string, photos []tile) {
	pages := (len(photos) + listPageSize - 1) / listPageSize
	page := 1
	if q := r.URL.Query().Get("page"); q != "" {
		page, _ = strconv.Atoi(q)
	}
	if page < 1 || page > pages {
		a.notFound(w, r)
		return
	}
	pageURL := func(n int) string {
		if n < 1 || n > pages {
			return ""
		}
		if n == 1 {
			return base
		}
		return fmt.Sprintf("%s?page=%d", base, n)
	}
	start := (page - 1) * listPageSize
	a.render(w, a.TplList, listPage{
		Title:    title,
		URL:      pageURL(page),
		Total:    len(photos),
		Sections: []listSection{{Photos: photos[start:min(start+listPageSize, len(photos))]}},
		PrevURL:  pageURL(page - 1),
		NextURL:  pageURL(page + 1),
		Image:    c.cover(photos, nil),
		Page:     page,
		Pages:    pages,
	})
}

// themes lists the tags.txt entries that actually have photos.
func (a *App) themes(c *Catalog) []link {
	if c == nil {
		return nil
	}
	var out []link
	for _, t := range a.Tags {
		if n := len(c.Tagged(t)); n > 0 {
			out = append(out, link{Label: c.tagLabel(t), URL: tagURL(t), Count: n})
		}
	}
	return out
}

// tagIndexPage serves /t/: the homepage themes with a cover each, then the
// other subject tags.
func (a *App) tagIndexPage(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	c := a.catalog()
	if c == nil {
		a.notFound(w, r)
		return
	}
	themes := cardSection{Heading: "首頁輪替的主題"}
	used, covers := make(map[string]bool), make(map[string]bool)
	for _, t := range a.Tags {
		used[strings.ToLower(t)] = true
		if photos := c.Tagged(t); len(photos) > 0 {
			themes.Cards = append(themes.Cards, card{
				Title: c.tagLabel(t), Note: fmt.Sprintf("%d 張", len(photos)), URL: tagURL(t), Cover: c.cover(photos, covers),
			})
		}
	}
	rest := cardSection{Heading: "其他標籤"}
	for t, photos := range c.byTag {
		if len(photos) >= minTagPhotos && !used[t] && !gearTagExpr.MatchString(t) {
			rest.Links = append(rest.Links, link{Label: c.tagLabel(t), URL: tagURL(t), Count: len(photos)})
		}
	}
	sortLinks(rest.Links)
	a.render(w, a.TplCards, cardPage{Title: "主題", URL: "/t/", Image: firstCover(themes), Sections: []cardSection{themes, rest}})
}

// nav is the site menu. The collection pages need the catalog, so without a
// database there is nothing to link to.
func (a *App) nav() []link {
	c := a.catalog()
	if c == nil {
		return nil
	}
	var out []link
	if len(c.picks) > 0 {
		out = append(out, link{Label: "代表作", URL: "/picks/"})
	}
	return append(out,
		link{Label: "旅程", URL: "/trips/"},
		link{Label: "主題", URL: "/t/"},
		link{Label: "相機與底片", URL: "/gear/"},
	)
}

// firstCover is the preview image of an overview page.
func firstCover(sections ...cardSection) tile {
	for _, s := range sections {
		if len(s.Cards) > 0 {
			return s.Cards[0].Cover
		}
	}
	return tile{}
}
