package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/ivy/almanac/hostile"
)

// searchLimit is the most results GitHub serves for one search.
const searchLimit = 1000

// Holding says which repositories may hold an author's open pull requests. It only rules
// repositories out: PullsBy is still what lists a repository's pull requests.
type Holding struct {
	// repos is nil when the search could not answer, so nothing is ruled out.
	repos map[string]bool
}

// Has reports whether repo may hold one.
func (h Holding) Has(repo hostile.Slug) bool {
	return h.repos == nil || h.repos[strings.ToLower(repo.String())]
}

// Holding searches for the open pull requests author opened in owner's repositories, so a
// scan need not ask each repository. A search GitHub refuses, cuts short or calls incomplete
// rules nothing out, because a repository skipped by mistake would read as all clear. GitHub
// indexes a new pull request a moment after it opens, so the next scan finds that one.
func (c *Client) Holding(ctx context.Context, owner, author string) (Holding, error) {
	query := "is:pr is:open archived:false user:" + owner + " author:" + searchAuthor(author)
	repos := map[string]bool{}
	for page, seen := 1, 0; ; page++ {
		var found struct {
			Total      int  `json:"total_count"`
			Incomplete bool `json:"incomplete_results"`
			Items      []struct {
				Repository string `json:"repository_url"`
			} `json:"items"`
		}
		path := fmt.Sprintf("/search/issues?q=%s&per_page=%d&page=%d", url.QueryEscape(query), perPage, page)
		if err := c.getJSON(ctx, path, &found); err != nil {
			var refusal *Refusal
			if errors.As(err, &refusal) && refusal.Status == http.StatusUnprocessableEntity {
				return Holding{}, nil
			}
			return Holding{}, err
		}
		for _, item := range found.Items {
			_, name, ok := strings.Cut(item.Repository, "/repos/")
			if !ok {
				return Holding{}, nil
			}
			repos[strings.ToLower(name)] = true
		}
		seen += len(found.Items)
		switch {
		case found.Incomplete || found.Total > searchLimit:
			return Holding{}, nil
		case seen >= found.Total:
			return Holding{repos: repos}, nil
		case len(found.Items) == 0:
			return Holding{}, nil
		}
	}
}

// searchAuthor is a login as search names it: an App's bot, renovate[bot], is app/renovate.
func searchAuthor(login string) string {
	if app, isApp := strings.CutSuffix(login, "[bot]"); isApp {
		return "app/" + app
	}
	return login
}
