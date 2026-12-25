package main

import (
	"fmt"
	"net/http"
)

// gear is a camera, a film or a technique, recognised by any of its tags.
// Names follow the photo titles.
type gear struct {
	Slug, Name string
	Tags       []string
}

var gearGroups = []struct {
	Heading string
	Items   []gear
}{
	{"相機", []gear{
		{"nikon-fm2", "Nikon FM2", []string{"fm2"}},
		{"lomo-lc-a-plus", "Lomo LC-A+", []string{"lc-a+"}},
		{"lomo-lc-a-120", "Lomo LC-A 120", []string{"lc-a 120", "lc-a120"}},
		{"canon-6d", "Canon 6D", []string{"canon6d"}},
		{"supersampler", "SuperSampler", []string{"supersampler"}},
		{"canon-350d", "Canon 350D", []string{"350d"}},
		{"canon-eos-7", "Canon EOS 7", []string{"eos7"}},
		{"minolta-autocord", "Minolta AUTOCORD", []string{"autocord"}},
	}},
	{"底片", []gear{
		{"agfa-vistaplus", "AGFA VISTAPlus", []string{"vistaplus"}},
		{"kodak-colorplus", "Kodak ColorPlus", []string{"colorplus"}},
		{"kodak-ultramax", "Kodak UltraMax", []string{"ultramax"}},
		{"kodak-tri-x", "Kodak TRI-X", []string{"tri-x"}},
		{"fujifilm-x-tra", "Fujifilm X-TRA", []string{"x-tra"}},
		{"lomography-redscale", "Lomography Redscale", []string{"redscale"}},
		{"kodak-ektar", "Kodak Pro Ektar", []string{"ektar"}},
		{"fujifilm-500d-8592", "Fujifilm 500D 8592", []string{"8592"}},
		{"kodak-500t-5219", "KODAK 500T 5219", []string{"5219"}},
		{"fujicolor-pro-400h", "FUJICOLOR PRO 400H", []string{"pro400h", "400h"}},
		{"fujichrome-rvp50", "FUJICHROME Velvia RVP50", []string{"rvp50"}},
		{"fujicolor-gyomuyou", "FUJICOLOR 業務用", []string{"業務用"}},
		{"lomochrome-purple", "LomoChrome Purple", []string{"purple"}},
		{"lomochrome-turquoise", "LomoChrome Turquoise", []string{"turquoise"}},
		{"agfa-ct-precisa", "Agfa CT Precisa", []string{"precisa"}},
		{"ultrafine-extreme", "Ultrafine Extreme", []string{"ultrafine"}},
		{"kodak-tmax", "Kodak TMAX", []string{"tmax"}},
		{"fujifilm-250d-8563", "Fujifilm 250D 8563", []string{"8563"}},
		{"kono", "KONO!", []string{"kono!"}},
		{"revolog", "Revolog", []string{"revolog"}},
	}},
	{"拍法", []gear{
		{"blackandwhite", "黑白", []string{"blackandwhite", "bw", "wb"}},
		{"double-exposure", "雙重曝光", []string{"double_exposure", "double"}},
		{"cross-process", "正片負沖", []string{"xpro", "etoc", "e6toc41"}},
		{"moviefilms", "電影底片", []string{"moviefilms"}},
		{"splitzer", "Splitzer 分割曝光", []string{"splitzer"}},
	}},
}

// withGear returns the photos carrying any of the tags, newest first.
func (c *Catalog) withGear(g gear) []tile {
	seen := make(map[*catPhoto]bool)
	for _, t := range g.Tags {
		for _, p := range c.byTag[t] {
			seen[p] = true
		}
	}
	out := make([]tile, 0, len(seen))
	for i := len(c.photos) - 1; i >= 0 && len(out) < len(seen); i-- {
		if seen[c.photos[i]] {
			out = append(out, c.photos[i].tile)
		}
	}
	return out
}

// gearIndex serves /gear/.
func (a *App) gearIndex(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	c := a.catalog()
	if c == nil {
		a.notFound(w, r)
		return
	}
	data := cardPage{Title: "相機與底片", URL: "/gear/"}
	covers := make(map[string]bool)
	for _, group := range gearGroups {
		s := cardSection{Heading: group.Heading}
		for _, g := range group.Items {
			if photos := c.withGear(g); len(photos) > 0 {
				s.Cards = append(s.Cards, card{
					Title: g.Name, Note: fmt.Sprintf("%d 張", len(photos)), URL: "/gear/" + g.Slug, Cover: c.cover(photos, covers),
				})
			}
		}
		data.Sections = append(data.Sections, s)
	}
	data.Image = firstCover(data.Sections...)
	a.render(w, a.TplCards, data)
}

// gearPage serves /gear/{slug}.
func (a *App) gearPage(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	if c := a.catalog(); c != nil {
		for _, group := range gearGroups {
			for _, g := range group.Items {
				if g.Slug == r.PathValue("slug") {
					a.pagedList(w, r, c, g.Name, "/gear/"+g.Slug, c.withGear(g))
					return
				}
			}
		}
	}
	a.notFound(w, r)
}
