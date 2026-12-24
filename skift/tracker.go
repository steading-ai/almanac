// Package skift is a [Tracker] that files work and questions as nodes in a skift graph. See
// https://github.com/steading-ai/skift.
package skift

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/hostile/reveal"
	"github.com/ivy/almanac/internal/fence"
)

const (
	// label marks every node Almanac files.
	label = "almanac"
	// untrustedLabel marks a node whose body quotes text an attacker could have written, so a
	// worker can refuse it at claim time.
	untrustedLabel = "untrusted-input"
	// longestSlug is the longest slug skift accepts.
	longestSlug = 100

	// A request names a status one way, and a reply names it another.
	openInRequest = "STATUS_OPEN"
	openInReply   = "open"
)

// Tracker is effect.Tracker on skift. File makes a task in the target's project. Ask makes the
// same assigned to a user, which is a gate that agents cannot claim. Resolve completes nodes
// Almanac filed, with the evidence as their result (R-41).
//
// Skift has no field for an external key yet, so each node carries its key as a label, and a
// retry looks for that label first. Skift also dedupes on the request id, which covers an
// identical retry. alreadyFiled is the one place to change when skift grows a key
// (https://github.com/steading-ai/skift/issues/180).
type Tracker struct{ client *client }

var _ effect.Tracker = (*Tracker)(nil)

// NewTracker is a tracker on the skift at address, its unix socket's path or its http:// or
// https:// URL.
func NewTracker(address string) *Tracker { return &Tracker{client: newClient(address)} }

// File files a task whose body is quoted as inert text.
func (t *Tracker) File(ctx context.Context, key string, issue effect.Issue) error {
	return t.create(ctx, key, issue.Target, newNode{Title: issue.Title}, "", issue.Body)
}

// Ask files a question only a person can answer, naming the pull request it is about if there
// is one.
func (t *Tracker) Ask(ctx context.Context, key string, question effect.Question) error {
	preface := ""
	if question.Pull != 0 {
		preface = fmt.Sprintf("About pull request #%d.", question.Pull)
	}
	return t.create(ctx, key, question.Target, newNode{Title: question.Question, AssigneeKind: "ASSIGNEE_KIND_USER"}, preface, question.Body)
}

// Resolve completes the open nodes closing names. A node already done or dropped is left alone.
func (t *Tracker) Resolve(ctx context.Context, key string, closing effect.Closing) error {
	slug, err := project(closing.Target)
	if err != nil {
		return err
	}
	nodes, err := t.closes(ctx, slug, closing)
	if err != nil {
		return err
	}
	for _, n := range nodes {
		if err := t.close(ctx, key, slug, n, closing.Evidence); err != nil {
			return err
		}
	}
	return nil
}

// newNode is the createNode operation.
type newNode struct {
	Kind         string   `json:"kind"`
	Title        string   `json:"title"`
	Body         string   `json:"body"`
	Labels       []string `json:"labels"`
	AssigneeKind string   `json:"assigneeKind,omitempty"`
}

// completeNode is the completeNode operation.
type completeNode struct {
	Node   string `json:"node"`
	Result result `json:"result"`
}

type result struct {
	Body string `json:"body"`
}

// op is one operation of a patch: exactly one field is set.
type op struct {
	CreateNode   *newNode      `json:"createNode,omitempty"`
	CompleteNode *completeNode `json:"completeNode,omitempty"`
}

type applyPatch struct {
	RequestID string `json:"requestId"`
	Project   string `json:"project"`
	Ops       []op   `json:"ops"`
}

type nodeFilter struct {
	Projects  []string `json:"projects"`
	Labels    []string `json:"labels"`
	AnyLabels []string `json:"anyLabels,omitempty"`
	Status    string   `json:"status,omitempty"`
}

type listNodes struct {
	Filter    nodeFilter `json:"filter"`
	PageSize  int        `json:"pageSize,omitempty"`
	PageToken string     `json:"pageToken,omitempty"`
	View      string     `json:"view"`
}

// nodePage is a reply. Skift's replies use the proto's own field names, not proto-JSON's camel case.
type nodePage struct {
	Nodes         []node `json:"nodes"`
	NextPageToken string `json:"next_page_token"`
}

// node is what closing a node reads of it. Proto-JSON writes an int64 as a string, and
// json.Number reads either.
type node struct {
	Number json.Number `json:"number"`
	Status string      `json:"status"`
	Labels []string    `json:"labels"`
}

// project is the skift project for target: the whole of it, lowercased, which must meet skift's
// rule for a slug.
func project(target hostile.Slug) (string, error) {
	name := strings.ToLower(target.String())
	refused := func(r rune) bool { return r == '/' || r == '#' || unicode.IsSpace(r) }
	if name == "" || len(name) > longestSlug || strings.ContainsFunc(name, refused) {
		return "", fmt.Errorf("the target `%s` is not a skift project slug: 1 to %d characters, none of `/`, `#` or whitespace", name, longestSlug)
	}
	return name, nil
}

// keyLabel is the label a node carries for its delivery key. The Rust tracker and importers
// compute the same one, so it must not change.
func keyLabel(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "almanac-key:" + hex.EncodeToString(sum[:])[:16]
}

// requestID attributes the write to Almanac, and makes an identical retry the same request.
func requestID(parts ...string) string {
	hash := sha256.New()
	for _, part := range parts {
		_ = binary.Write(hash, binary.BigEndian, uint64(len(part)))
		hash.Write([]byte(part))
	}
	return "almanac-" + hex.EncodeToString(hash.Sum(nil))
}

// create files n with body fenced under preface, unless a node in any status already carries
// key. The node is labelled untrusted-input exactly when the fence quotes something.
func (t *Tracker) create(ctx context.Context, key string, target hostile.Slug, n newNode, preface string, body hostile.Of[string]) error {
	slug, err := project(target)
	if err != nil {
		return err
	}
	if err := t.ensureProject(ctx, slug); err != nil {
		return err
	}
	if filed, err := t.alreadyFiled(ctx, slug, key); err != nil || filed {
		return err
	}
	n.Kind = "task"
	n.Labels = []string{label, keyLabel(key)}
	n.Body = preface
	if shown := fence.Text(reveal.Value(body)); shown != "" {
		n.Labels = append(n.Labels, untrustedLabel)
		if preface != "" {
			n.Body += "\n\n"
		}
		n.Body += shown
	}
	patch := applyPatch{RequestID: requestID(key, n.Title, n.Body), Project: slug, Ops: []op{{CreateNode: &n}}}
	return t.client.call(ctx, "filing the node", "ApplyPatch", patch, nil)
}

func (t *Tracker) ensureProject(ctx context.Context, slug string) error {
	err := t.client.call(ctx, "looking up the project", "GetProject", map[string]string{"project": slug}, nil)
	if !isNotFound(err) {
		return err
	}
	create := map[string]string{"requestId": "almanac-project-" + slug, "title": slug, "slug": slug}
	return t.client.call(ctx, "creating the project", "CreateProject", create, nil)
}

func (t *Tracker) alreadyFiled(ctx context.Context, slug, key string) (bool, error) {
	var page nodePage
	err := t.client.call(ctx, "listing nodes", "ListNodes", listNodes{
		Filter:   nodeFilter{Projects: []string{slug}, Labels: []string{label, keyLabel(key)}},
		PageSize: 1,
		View:     "VIEW_REFS",
	}, &page)
	return len(page.Nodes) > 0, err
}

// closes finds the nodes closing names. A named node Almanac did not file is refused.
func (t *Tracker) closes(ctx context.Context, slug string, closing effect.Closing) ([]node, error) {
	if name := closing.Name.String(); name != "" {
		return t.named(ctx, slug, name)
	}
	if len(closing.Keys) == 0 {
		return nil, nil
	}
	list := listNodes{Filter: nodeFilter{Projects: []string{slug}, Labels: []string{label}, Status: openInRequest}, View: "VIEW_REFS"}
	for _, key := range closing.Keys {
		list.Filter.AnyLabels = append(list.Filter.AnyLabels, keyLabel(key))
	}
	var nodes []node
	for {
		var page nodePage
		if err := t.client.call(ctx, "listing nodes", "ListNodes", list, &page); err != nil {
			return nil, err
		}
		nodes = append(nodes, page.Nodes...)
		if page.NextPageToken == "" {
			return nodes, nil
		}
		list.PageToken = page.NextPageToken
	}
}

func (t *Tracker) named(ctx context.Context, slug, name string) ([]node, error) {
	number, err := strconv.ParseUint(name, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("`%s` is not a node number, so there is no node in %s to close: name a skift node by its number", name, slug)
	}
	var found struct {
		Node node `json:"node"`
	}
	get := map[string]string{"project": slug, "node": fmt.Sprintf("#%d", number), "view": "VIEW_SUMMARY"}
	if err := t.client.call(ctx, "reading the node", "GetNode", get, &found); err != nil {
		return nil, err
	}
	if !slices.Contains(found.Node.Labels, label) {
		return nil, fmt.Errorf("%s#%d has no `%s` label, so almanac did not file it and will not close it: close it by hand if it is done", slug, number, label)
	}
	return []node{found.Node}, nil
}

func (t *Tracker) close(ctx context.Context, key, slug string, n node, evidence string) error {
	if n.Status != openInReply {
		return nil
	}
	number, err := strconv.ParseUint(n.Number.String(), 10, 64)
	if err != nil {
		return fmt.Errorf("a node in %s came back with no number, so it cannot be closed: this is a bug in almanac or a change in skift's API", slug)
	}
	reference := fmt.Sprintf("#%d", number)
	body := "Closing on this evidence:\n\n" + fence.Text(evidence)
	patch := applyPatch{
		RequestID: requestID(key, reference, body),
		Project:   slug,
		Ops:       []op{{CompleteNode: &completeNode{Node: reference, Result: result{Body: body}}}},
	}
	return t.client.call(ctx, "closing the node", "ApplyPatch", patch, nil)
}
