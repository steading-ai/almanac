package github

import (
	"context"
	"fmt"
)

// login is the account this client writes as: the owner of a [Token], or an [App]'s bot. GitHub
// is asked once, and the answer kept. An installation's token given as a Token has no answer,
// because GitHub does not say whose it is.
func (c *Client) login(ctx context.Context) (string, error) {
	c.identifying.Lock()
	defer c.identifying.Unlock()
	if c.identity != "" {
		return c.identity, nil
	}
	var account struct {
		Login string `json:"login"`
		Slug  string `json:"slug"`
	}
	path := "/user"
	if _, isApp := c.auth.(App); isApp {
		path = "/app"
	}
	if err := c.getJSON(ctx, path, &account); err != nil {
		return "", fmt.Errorf("cannot tell which account Almanac writes as, so it cannot tell its own issues and comments from anyone else's: use a GitHub App or a personal access token: %w", err)
	}
	login := account.Login
	if path == "/app" && account.Slug != "" {
		login = account.Slug + "[bot]"
	}
	if login == "" {
		return "", fmt.Errorf("GitHub answered %s without naming the account Almanac writes as, so it cannot tell its own issues and comments from anyone else's", path)
	}
	c.identity = login
	return login, nil
}
