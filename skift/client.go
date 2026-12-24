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
)

const (
	service = "skift.v1.GraphService"
	timeout = 30 * time.Second
	// socketHost is a placeholder: over a unix socket, the socket is the destination.
	socketHost = "http://skift"
	// longestCode bounds what is repeated of an error's code.
	longestCode = 32
)

// failure is why a call failed. It carries nothing the server or the transport said in free
// text, since that can echo the request, and the request holds hostile text.
type failure struct {
	// status and code are set when skift answered with a Connect error, such as not_found.
	status int
	code   string
	// unreachable is why there was no usable answer, when there was none.
	unreachable string
}

func (f *failure) Error() string {
	if f.unreachable != "" {
		return "skift could not be reached: " + f.unreachable
	}
	return fmt.Sprintf("skift refused the request: HTTP %d, code `%s`", f.status, f.code)
}

func isNotFound(err error) bool {
	var f *failure
	return errors.As(err, &f) && f.code == "not_found"
}

// client speaks skift's Connect protocol, as JSON over unary POSTs. The messages are proto-JSON:
// see proto/skift/v1/service.proto in https://github.com/steading-ai/skift.
type client struct {
	http *http.Client
	base string
}

func newClient(address string) *client {
	if strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://") {
		return &client{http: &http.Client{Timeout: timeout}, base: strings.TrimRight(address, "/")}
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", address)
	}
	return &client{http: &http.Client{Timeout: timeout, Transport: &http.Transport{DialContext: dial}}, base: socketHost}
}

// call sends request to method and decodes the reply into reply, unless it is nil. A failure
// says what was being done, as action.
func (c *client) call(ctx context.Context, action, method string, request, reply any) error {
	if err := c.post(ctx, method, request, reply); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

func (c *client) post(ctx context.Context, method string, request, reply any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+service+"/"+method, bytes.NewReader(body))
	if err != nil {
		return &failure{unreachable: "its address is not a URL or a socket path"}
	}
	post.Header.Set("Content-Type", "application/json")
	post.Header.Set("Connect-Protocol-Version", "1")
	response, err := c.http.Do(post)
	if err != nil {
		return &failure{unreachable: whyUnsent(err)}
	}
	defer func() { _ = response.Body.Close() }()
	var answer json.RawMessage
	if err := json.NewDecoder(response.Body).Decode(&answer); err != nil {
		return &failure{unreachable: "the reply was not JSON"}
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return &failure{status: response.StatusCode, code: codeIn(answer)}
	}
	if reply == nil {
		return nil
	}
	if err := json.Unmarshal(answer, reply); err != nil {
		return &failure{unreachable: "the reply was not the JSON expected"}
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
