package skift_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
)

// object is a JSON object, as sent or answered.
type object = map[string]any

// fake is a skift that answers the few RPCs the tracker uses, and remembers what it was asked.
type fake struct {
	mu       sync.Mutex
	projects []string
	nodes    []object
	calls    []call
	// pageSize is how many nodes a listing returns at once, or 0 for all of them.
	pageSize int
	// breakPatch makes ApplyPatch fail with this status and body.
	breakPatch  int
	brokenReply string
}

type call struct {
	method  string
	request object
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	method, found := strings.CutPrefix(r.URL.Path, "/skift.v1.GraphService/")
	var request object
	if !found || r.Method != http.MethodPost || r.Header.Get("Connect-Protocol-Version") != "1" ||
		r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&request) != nil {
		answer(w, http.StatusUnsupportedMediaType, object{"code": "unknown"})
		return
	}
	f.calls = append(f.calls, call{method, request})
	if method == "ApplyPatch" && f.breakPatch != 0 {
		w.WriteHeader(f.breakPatch)
		_, _ = w.Write([]byte(f.brokenReply))
		return
	}
	status, reply := f.rpc(method, request)
	answer(w, status, reply)
}

func answer(w http.ResponseWriter, status int, reply object) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(reply)
}

func (f *fake) rpc(method string, request object) (int, object) {
	project, _ := request["project"].(string)
	switch method {
	case "GetProject":
		if slices.Contains(f.projects, project) {
			return http.StatusOK, object{"project": object{"slug": project}}
		}
		return http.StatusNotFound, object{"code": "not_found", "message": "no project; " + echoed}
	case "CreateProject":
		f.projects = append(f.projects, request["slug"].(string))
		return http.StatusOK, object{"project": object{"slug": request["slug"]}}
	case "ListNodes":
		for _, name := range request["filter"].(object)["projects"].([]any) {
			if !slices.Contains(f.projects, name.(string)) {
				return http.StatusNotFound, object{"code": "not_found", "message": "no project; " + echoed}
			}
		}
		return http.StatusOK, f.list(request)
	case "GetNode":
		if n := f.node(request["node"]); n != nil {
			return http.StatusOK, object{"node": n}
		}
		return http.StatusNotFound, object{"code": "not_found"}
	case "ApplyPatch":
		return http.StatusOK, f.apply(request["ops"].([]any)[0].(object))
	}
	return http.StatusNotFound, object{"code": "unimplemented"}
}

func (f *fake) node(reference any) object {
	for _, n := range f.nodes {
		if "#"+n["number"].(string) == reference {
			return n
		}
	}
	return nil
}

func (f *fake) apply(op object) object {
	if complete, ok := op["completeNode"].(object); ok {
		n := f.node(complete["node"])
		n["status"], n["result"] = "done", complete["result"]
		return object{"nodes": []object{n}}
	}
	n := op["createNode"].(object)
	n["number"], n["status"] = fmt.Sprint(len(f.nodes)+1), "open"
	f.nodes = append(f.nodes, n)
	return object{"nodes": []object{n}}
}

func (f *fake) list(request object) object {
	matching := []object{}
	for _, n := range f.nodes {
		if matches(n, request["filter"].(object)) {
			matching = append(matching, n)
		}
	}
	from := 0
	if token, _ := request["pageToken"].(string); token != "" {
		_, _ = fmt.Sscan(token, &from)
	}
	matching = matching[from:]
	if f.pageSize == 0 || len(matching) <= f.pageSize {
		return object{"nodes": matching}
	}
	return object{"nodes": matching[:f.pageSize], "next_page_token": fmt.Sprint(from + f.pageSize)}
}

// matches is skift's NodeFilter, for the fields the tracker sends: every one of labels, at least
// one of anyLabels, and status, which a request names STATUS_OPEN and a reply names open.
func matches(n, filter object) bool {
	labels := n["labels"].([]any)
	has := func(label any) bool { return slices.Contains(labels, label) }
	lacks := func(label any) bool { return !has(label) }
	if slices.ContainsFunc(filter["labels"].([]any), lacks) {
		return false
	}
	if anyOf, ok := filter["anyLabels"].([]any); ok && !slices.ContainsFunc(anyOf, has) {
		return false
	}
	status, ok := filter["status"].(string)
	return !ok || strings.ToLower(strings.TrimPrefix(status, "STATUS_")) == n["status"]
}

// asked are the requests made to method.
func (f *fake) asked(method string) []object {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []object
	for _, c := range f.calls {
		if c.method == method {
			out = append(out, c.request)
		}
	}
	return out
}

func (f *fake) called() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.calls {
		out = append(out, c.method)
	}
	return out
}

func (f *fake) forget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func (f *fake) statuses() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, n := range f.nodes {
		out = append(out, n["status"].(string))
	}
	return out
}
