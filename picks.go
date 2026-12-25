package main

import (
	"net/http"
	"os"
	"regexp"
	"strings"
)

const (
	picksFile = "./picks.list"
	// minFeaturedPicks is how many picks it takes before the homepage draws its
	// daily photo from them; fewer would repeat within the week.
	minFeaturedPicks = 7
)

// pickExpr accepts a bare photo id or a pasted Flickr / photo page URL.
var pickExpr = regexp.MustCompile(`^(?:\S*/(?:p|photos/[^/\s]+)/)?([0-9]{6,20})\b`)

// readPicks returns the photo ids in the hand-made selection, in file order.
// Blank lines and # comments are skipped; a missing file means no selection.
func readPicks(path string) []string {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for line := range strings.Lines(string(b)) {
		if m := pickExpr.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out = append(out, m[1])
		}
	}
	return out
}

// setPicks keeps the ids that exist in the collection, once each.
func (c *Catalog) setPicks(ids []string) {
	seen := make(map[string]bool)
	for _, id := range ids {
		if p := c.byID[id]; p != nil && !seen[id] {
			seen[id] = true
			c.picks = append(c.picks, p.tile)
		}
	}
}

// picks serves /picks/, the photographer's own selection in the given order.
func (a *App) picks(w http.ResponseWriter, r *http.Request) {
	logs(r, "")
	c := a.catalog()
	if c == nil || len(c.picks) == 0 {
		a.notFound(w, r)
		return
	}
	a.render(w, a.TplPicks, listPage{Title: "代表作", URL: "/picks/", Image: c.picks[0], Total: len(c.picks), Sections: []listSection{{Photos: c.picks}}})
}
