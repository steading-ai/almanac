package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/hostile/reveal"
	"github.com/ivy/almanac/internal/fence"
)

// label marks every issue Almanac files, so a retry looks only among them.
const label = "almanac"

// Issues is effect.Tracker on GitHub. File opens an issue. Ask reaches a person on the pull
// request it is about, with a comment and an assignment, or as an issue when it is about no
// pull request. Resolve closes an issue Almanac filed, with a comment holding the evidence
// (R-41).
//
// GitHub offers no idempotency key, so each issue and comment carries its key in a marker, and
// nothing is sent, or sent again, without looking for that marker first ([Issues.once]). Anyone
// can write a marker, so only one in an item the client's own account wrote counts. An almanac
// that changes accounts therefore no longer recognises, or closes, what it filed before.
type Issues struct {
	client *Client
	person string
}

var _ effect.Tracker = (*Issues)(nil)

// NewIssues is a tracker that writes through client. Questions go to person, a GitHub login,
// who is mentioned and assigned; with no person they are asked of no one in particular.
func NewIssues(client *Client, person string) *Issues {
	return &Issues{client: client, person: person}
}

const markerStart = "<!-- almanac:"

func marker(key string) string { return markerStart + key + " -->" }

// carriesKey reports whether body was written under key. Almanac writes its marker after
// everything it quotes, so only the last one counts: quoted text may hold a copy of another.
func carriesKey(body, key string) bool {
	last := strings.LastIndex(body, markerStart)
	return last >= 0 && strings.HasPrefix(body[last:], marker(key))
}

func (t *Issues) mention() string {
	if t.person == "" {
		return ""
	}
	return "@" + t.person + " "
}

func (t *Issues) assignees() []string {
	if t.person == "" {
		return []string{}
	}
	return []string{t.person}
}

// File opens an issue whose body is quoted as inert text. It is assigned to no one: it is work
// for later, not a question.
func (t *Issues) File(ctx context.Context, key string, issue effect.Issue) error {
	return t.open(ctx, key, issue.Target, issue.Title, quoted(issue.Body), []string{})
}

// Ask puts a question to the person, on the pull request it is about if there is one.
func (t *Issues) Ask(ctx context.Context, key string, question effect.Question) error {
	if question.Pull != 0 {
		return t.askOnPull(ctx, key, question)
	}
	text := t.mention() + question.Question + "\n\n" + quoted(question.Body)
	return t.open(ctx, key, question.Target, question.Question, text, t.assignees())
}

// written is what says who wrote an issue or a comment, and under which key.
type written struct {
	Body *string `json:"body"`
	// User is nil when the account is gone.
	User *struct {
		Login string `json:"login"`
	} `json:"user"`
}

// wrote reports whether Almanac wrote item under one of keys. It is an error, and not a no, when
// GitHub does not say which account Almanac is: a no would post again on every attempt.
func (t *Issues) wrote(ctx context.Context, item written, keys ...string) (bool, error) {
	if item.Body == nil || item.User == nil || !slices.ContainsFunc(keys, func(key string) bool { return carriesKey(*item.Body, key) }) {
		return false, nil
	}
	login, err := t.client.login(ctx)
	return err == nil && item.User.Login == login, err
}

// wroteAny is wrote for any item of a list of issues or comments.
func (t *Issues) wroteAny(ctx context.Context, items []json.RawMessage, key string) (bool, error) {
	for _, raw := range items {
		var item written
		if json.Unmarshal(raw, &item) != nil {
			continue
		}
		if ours, err := t.wrote(ctx, item, key); ours || err != nil {
			return ours, err
		}
	}
	return false, nil
}

// once posts body to path unless Almanac wrote an item listed at listed under key already.
func (t *Issues) once(ctx context.Context, key, listed, path string, body any) error {
	made := func(ctx context.Context) (bool, error) {
		items, err := t.client.all(ctx, listed)
		if err != nil {
			return false, err
		}
		return t.wroteAny(ctx, items, key)
	}
	if found, err := made(ctx); found || err != nil {
		return err
	}
	return t.client.create(ctx, path, body, made)
}

func (t *Issues) open(ctx context.Context, key string, target hostile.Slug, title, text string, assignees []string) error {
	issue := map[string]any{
		"title":     title,
		"body":      text + "\n\n" + marker(key) + "\n",
		"labels":    []string{label},
		"assignees": assignees,
	}
	path := "/repos/" + target.String() + "/issues"
	return t.once(ctx, key, path+"?state=all&labels="+label, path, issue)
}

// askOnPull assigns first, which is safe to repeat, so a retry after a crash between the two
// still assigns, and the marker keeps it to one comment.
func (t *Issues) askOnPull(ctx context.Context, key string, question effect.Question) error {
	thread := fmt.Sprintf("/repos/%s/issues/%d", question.Target, question.Pull)
	if t.person != "" {
		if err := t.client.write(ctx, http.MethodPost, thread+"/assignees", map[string]any{"assignees": t.assignees()}, nil); err != nil {
			return err
		}
	}
	text := t.mention() + question.Question + "\n\n" + quoted(question.Body) + "\n\n" + marker(key) + "\n"
	return t.once(ctx, key, thread+"/comments", thread+"/comments", map[string]string{"body": text})
}

// issueEntry is what closing an issue reads of it.
type issueEntry struct {
	written
	Number uint64 `json:"number"`
	State  string `json:"state"`
	Labels []struct {
		Name string `json:"name"`
	} `json:"labels"`
	// Pull is set when the issue is a pull request, which GitHub also serves as an issue.
	Pull json.RawMessage `json:"pull_request"`
}

func (i issueEntry) isPull() bool { return len(i.Pull) > 0 && string(i.Pull) != "null" }

// Resolve closes the issues closing names, each with a comment holding the evidence. An issue
// already closed is left alone.
func (t *Issues) Resolve(ctx context.Context, key string, closing effect.Closing) error {
	found, err := t.closes(ctx, closing)
	if err != nil {
		return err
	}
	for _, issue := range found {
		if err := t.close(ctx, key, closing, issue); err != nil {
			return err
		}
	}
	return nil
}

// closes finds the issues closing names. Only an issue Almanac filed is closed, and never a pull
// request, so a named one without the label is refused.
func (t *Issues) closes(ctx context.Context, closing effect.Closing) ([]issueEntry, error) {
	if name := closing.Name.String(); name != "" {
		number, err := strconv.ParseUint(name, 10, 64)
		if err != nil {
			return nil, diag.CloseRefused(fmt.Sprintf("%q in %s", name, closing.Target), "it is not an issue number, and a GitHub issue is named by its number")
		}
		issueName := fmt.Sprintf("%s#%d", closing.Target, number)
		var issue issueEntry
		if err := t.client.getJSON(ctx, fmt.Sprintf("/repos/%s/issues/%d", closing.Target, number), &issue); err != nil {
			return nil, err
		}
		if issue.isPull() {
			return nil, diag.CloseRefused(issueName, "it is a pull request, and its repository's rules and people decide that")
		}
		for _, l := range issue.Labels {
			if l.Name == label {
				return []issueEntry{issue}, nil
			}
		}
		return nil, diag.CloseRefused(issueName, fmt.Sprintf("it has no %q label, so Almanac did not file it", label))
	}
	if len(closing.Keys) == 0 {
		return nil, nil
	}
	items, err := t.client.all(ctx, "/repos/"+closing.Target.String()+"/issues?state=all&labels="+label)
	if err != nil {
		return nil, err
	}
	var found []issueEntry
	for _, item := range items {
		var issue issueEntry
		if json.Unmarshal(item, &issue) != nil || issue.isPull() {
			continue
		}
		ours, err := t.wrote(ctx, issue.written, closing.Keys...)
		if err != nil {
			return nil, err
		}
		if ours {
			found = append(found, issue)
		}
	}
	return found, nil
}

// close comments before it closes, and the marker keeps it to one comment, so a retry after a
// crash between the two still closes.
func (t *Issues) close(ctx context.Context, key string, closing effect.Closing, issue issueEntry) error {
	if issue.State == "closed" {
		return nil
	}
	if issue.Number == 0 {
		return fmt.Errorf("an issue in %s came back with no number, so it cannot be closed: this is a bug in almanac or a change in GitHub's API", closing.Target)
	}
	thread := fmt.Sprintf("/repos/%s/issues/%d", closing.Target, issue.Number)
	text := "Closing on this evidence:\n\n" + fence.Text(closing.Evidence) + "\n\n" + marker(key) + "\n"
	if err := t.once(ctx, key, thread+"/comments", thread+"/comments", map[string]string{"body": text}); err != nil {
		return err
	}
	return t.client.write(ctx, http.MethodPatch, thread, map[string]string{"state": "closed", "state_reason": "completed"}, nil)
}

// quoted shows hostile text as inert code.
func quoted(body hostile.Of[string]) string { return fence.Text(reveal.Value(body)) }
