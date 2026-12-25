package skift

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/ivy/almanac/hostile"
)

const (
	service = "skift.v1.GraphService"
	timeout = 30 * time.Second
	// socketHost is a placeholder: over a unix socket, the socket is the destination.
	socketHost = "http://skift"
	// longestCode bounds what is repeated of an error's code.
	longestCode = 32
)

// Refusal is the HTTP status and Connect code, such as not_found, that skift refused a request
// with. An error for a refusal wraps one, so errors.As finds it. It leaves out what skift said in
// free text, since that can echo the request, and the request holds hostile text.
type Refusal struct {
	Status int
	Code   string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("skift refused the request: HTTP %d, code `%s`", r.Status, r.Code)
}

// unreachable is why there was no usable answer. Like a Refusal, it repeats nothing the server
// or the transport said.
type unreachable string

func (u unreachable) Error() string { return "skift could not be reached: " + string(u) }

func isNotFound(err error) bool {
	var refusal *Refusal
	return errors.As(err, &refusal) && refusal.Code == "not_found"
}

// Client speaks skift's Connect protocol, as JSON over unary POSTs. The messages are proto-JSON:
// see proto/skift/v1/service.proto in https://github.com/steading-ai/skift. A request may spell a
// field either way proto-JSON allows, but skift's replies use the proto's own names, such as
// next_page_token. It is safe for concurrent use.
type Client struct {
	http *http.Client
	base string
}

// NewClient is a client of the skift at address, its unix socket's path or its http:// or
// https:// URL.
func NewClient(address string) *Client {
	if strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://") {
		return &Client{http: &http.Client{Timeout: timeout}, base: strings.TrimRight(address, "/")}
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", address)
	}
	return &Client{http: &http.Client{Timeout: timeout, Transport: &http.Transport{DialContext: dial}}, base: socketHost}
}

// call sends request to method and decodes the reply into reply, unless it is nil. A failure
// says what was being done, as action.
func (c *Client) call(ctx context.Context, action, method string, request, reply any) error {
	if err := c.post(ctx, method, request, reply); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (c *Client) post(ctx context.Context, method string, request, reply any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+service+"/"+method, bytes.NewReader(body))
	if err != nil {
		return unreachable("its address is not a URL or a socket path")
	}
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("Connect-Protocol-Version", "1")
	response, err := c.http.Do(post)
	if err != nil {
		return unreachable(whyUnsent(err))
	}
	defer func() { _ = response.Body.Close() }()
	var answer json.RawMessage
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return unreachable("the reply was not JSON")
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &Refusal{Status: response.StatusCode, Code: codeIn(answer)}
	}
	if reply == nil {
		return nil
	}
	if err := json.Unmarshal(answer, reply); err != nil {
		return unreachable("the reply was not the JSON expected")
	}
	return nil
}

func whyUnsent(err error) string {
	var timedOut net.Error
	if errors.As(err, &timedOut) && timedOut.Timeout() {
		return "timed out"
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "dial" {
		return "connection failed"
	}
	return "request failed"
}

// codeIn is the Connect code in an error reply. Codes are short snake_case words. Anything else
// is not one, so it is not repeated.
func codeIn(answer json.RawMessage) string {
	var refusal struct {
		Code string `json:"code"`
	}
	isWord := func(r rune) bool { return r == '_' || 'a' <= r && r <= 'z' }
	if json.Unmarshal(answer, &refusal) != nil || refusal.Code == "" || len(refusal.Code) > longestCode ||
		strings.ContainsFunc(refusal.Code, func(r rune) bool { return !isWord(r) }) {
		return "unknown"
	}
	return refusal.Code
}

// Status is where a node stands, as a [NodeFilter] names it. A node read back says open, done or
// dropped.
type Status string

const (
	Open    Status = "STATUS_OPEN"
	Done    Status = "STATUS_DONE"
	Dropped Status = "STATUS_DROPPED"
)

// View is how much of each node a listing returns.
type View string

const (
	// Refs is a node's number, reference and status, and whether it is blocked, ready or claimed.
	Refs View = "VIEW_REFS"
	// Summary adds what choosing work needs, such as the title and labels.
	Summary View = "VIEW_SUMMARY"
	// Full is every field, the body included.
	Full View = "VIEW_FULL"
)

// NodeFilter picks nodes. Every field narrows, and an empty one does not.
type NodeFilter struct {
	Projects []string `json:"projects,omitempty"`
	// Labels are labels a node must all carry. AnyLabels are labels it must carry one of.
	Labels    []string `json:"labels,omitempty"`
	AnyLabels []string `json:"anyLabels,omitempty"`
	Status    Status   `json:"status,omitempty"`
}

type listNodes struct {
	Filter    NodeFilter `json:"filter"`
	PageSize  int        `json:"pageSize,omitempty"`
	PageToken string     `json:"pageToken,omitempty"`
	View      View       `json:"view"`
}

type nodePage struct {
	Nodes         []json.RawMessage `json:"nodes"`
	NextPageToken string            `json:"next_page_token"`
}

// Nodes are the nodes filter picks, from every page. A page that fails fails the whole read.
// Naming a project skift does not have is a [Refusal] with the code not_found.
//
// The pages are not a snapshot. Skift's page token counts into the nodes that match, so when one
// stops matching between two pages, another is skipped and there is no error. A filter on a
// status or a label can do this to a listing longer than a page.
func (c *Client) Nodes(ctx context.Context, filter NodeFilter, view View) ([]hostile.Of[json.RawMessage], error) {
	nodes, err := c.nodes(ctx, filter, view)
	if err != nil {
		return nil, err
	}
	out := make([]hostile.Of[json.RawMessage], len(nodes))
	for i, n := range nodes {
		out[i] = hostile.New(n)
	}
	return out, nil
}

func (c *Client) nodes(ctx context.Context, filter NodeFilter, view View) ([]json.RawMessage, error) {
	list := listNodes{Filter: filter, View: view}
	var nodes []json.RawMessage
	for {
		var page nodePage
		if err := c.call(ctx, "listing nodes", "ListNodes", list, &page); err != nil {
			return nil, err
		}
		nodes = append(nodes, page.Nodes...)
		if page.NextPageToken == "" {
			return nodes, nil
		}
		list.PageToken = page.NextPageToken
	}
}
