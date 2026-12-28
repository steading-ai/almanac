// Command almanac-demo holds the isolated demo's native fixtures: SimForge, StubModel, a
// synthetic npm registry and a control endpoint on numeric loopback. The broker and daemon
// execute the actual workflows. Everything here is in memory and resets on restart.
//
// It writes fixtures.env, which demo.py parses, into its working directory.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/ivy/almanac/harness/claude/stub"
	"github.com/ivy/almanac/simforge"
)

const (
	repo            = "fleet/demo"
	branch          = "renovate/demo-package"
	secret          = "synthetic-demo-webhook-secret"
	hook            = "http://127.0.0.1:8787/webhooks/github"
	controlAddress  = "127.0.0.1:8810"
	registryAddress = "127.0.0.1:8811"
	registryURL     = "http://" + registryAddress
)

type fixtures struct {
	forge       *simforge.Forge
	model       *stub.Model
	number      int
	initialHead string
}

// agent repairs the one broken file, then finishes once it sees the tool's result.
func agent(request json.RawMessage) stub.Turn {
	var r struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(request, &r)
	for _, m := range r.Messages {
		var blocks []struct {
			Type string `json:"type"`
		}
		// A message's content is a string or a list of blocks.
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			if b.Type == "tool_result" {
				return stub.Text(`{"summary":"repaired"}`)
			}
		}
	}
	return stub.Tool("mcp__sandbox__write_file", map[string]string{"path": "src/main.py", "content": "print('fixed')\n"})
}

// sourceTarball is the demo repository as GitHub's tarball endpoint serves it.
func sourceTarball() ([]byte, error) {
	const text = "print('broken')\n"
	var out bytes.Buffer
	zipped := gzip.NewWriter(&out)
	archive := tar.NewWriter(zipped)
	header := &tar.Header{Name: "repo-demo/src/main.py", Mode: 0o644, Size: int64(len(text)), Typeflag: tar.TypeReg}
	if err := archive.WriteHeader(header); err != nil {
		return nil, err
	}
	if _, err := archive.Write([]byte(text)); err != nil {
		return nil, err
	}
	if err := errors.Join(archive.Close(), zipped.Close()); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (f *fixtures) state(w http.ResponseWriter, _ *http.Request) {
	writes := []map[string]any{}
	for _, write := range f.forge.Writes() {
		writes = append(writes, map[string]any{"method": write.Method, "path": write.Path, "body": write.Body})
	}
	answer(w, map[string]any{
		"repo": repo, "number": f.number, "branch": branch,
		"initial_head": f.initialHead, "head": f.forge.Pull(repo, f.number).HeadSHA,
		"model_requests": len(f.model.Requests()), "writes": writes,
		"forge_url": f.forge.URL(), "model_url": f.model.URL,
		"registry_url": registryURL, "webhook_target": hook,
		"note": "Fixture observations only. No workflow state is inferred.",
	})
}

// ci finishes CI on the pull request's current head, and delivers the webhook.
func (f *fixtures) ci(ctx context.Context, w http.ResponseWriter, conclusion string) {
	head := f.forge.Pull(repo, f.number).HeadSHA
	id := f.forge.AddSuite(repo, simforge.FinishedSuite(head, branch, conclusion, "error: synthetic tests failed"))
	delivery := f.forge.SuiteCompleted(ctx, repo, id)
	answer(w, map[string]any{"head": head, "conclusion": conclusion, "delivery": delivery})
}

func (f *fixtures) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /state", f.state)
	mux.HandleFunc("POST /ci/fail", func(w http.ResponseWriter, r *http.Request) {
		f.ci(r.Context(), w, "failure")
	})
	mux.HandleFunc("POST /ci/success", func(w http.ResponseWriter, r *http.Request) {
		if f.forge.Pull(repo, f.number).HeadSHA == f.initialHead {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, "No repaired head yet; let the real daemon push first.")
			return
		}
		f.ci(r.Context(), w, "success")
	})
	mux.HandleFunc("POST /model/hold", func(w http.ResponseWriter, _ *http.Request) {
		f.model.Hold()
		_, _ = io.WriteString(w, "held\n")
	})
	mux.HandleFunc("POST /model/release", func(w http.ResponseWriter, _ *http.Request) {
		f.model.Release()
		_, _ = io.WriteString(w, "released\n")
	})
	return mux
}

// packages is the synthetic registry. The fixed old publish date is synthetic evidence, not
// an external registry call.
func packages() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{name}", func(w http.ResponseWriter, _ *http.Request) {
		answer(w, map[string]any{"time": map[string]string{"2.0.0": "2020-01-01T00:00:00Z"}})
	})
	return mux
}

func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}

func server(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
}

func run() error {
	// SIGTERM keeps its default, which ends the process at once: nothing here needs saving.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Bind fixed listeners before publishing fixture connection details.
	control, err := net.Listen("tcp", controlAddress)
	if err != nil {
		return err
	}
	defer func() { _ = control.Close() }()
	registry, err := net.Listen("tcp", registryAddress)
	if err != nil {
		return err
	}
	defer func() { _ = registry.Close() }()

	source, err := sourceTarball()
	if err != nil {
		return err
	}
	forge := simforge.Start()
	defer forge.Close()
	forge.AddRepo(simforge.PublicRepo(repo))
	forge.AddRepo(simforge.PublicRepo("fleet/ops"))
	forge.SetTarball(repo, source)
	pull := simforge.RenovatePull(branch, "Update synthetic demo-package")
	pull.Body = "| Package | Change |\n|---|---|\n| [demo-package](https://x) | [`1.0.0` → `2.0.0`](https://renovatebot.com/diffs/npm/demo-package/1.0.0/2.0.0) |\n"
	number := forge.AddPull(repo, pull)
	healthy := forge.AddPull(repo, simforge.RenovatePull("renovate/healthy", "Healthy synthetic update"))
	forge.AddSuite(repo, simforge.FinishedSuite(forge.Pull(repo, healthy).HeadSHA, "renovate/healthy", "success", ""))
	forge.DeliverTo(hook, secret)
	model, err := stub.Answering(agent)
	if err != nil {
		return err
	}
	defer func() { _ = model.Close() }()

	env := fmt.Sprintf(`export GITHUB_API_URL=%s
export GITHUB_TOKEN=t
export ALMANAC_OWNER=fleet
export ALMANAC_RENOVATE_AUTHOR='%s'
export ALMANAC_REGISTRY_URL=%s
export ANTHROPIC_BASE_URL=%s
export ANTHROPIC_API_KEY=stub
export ALMANAC_WEBHOOK_SECRET=%s
export ALMANAC_BROKER_LISTEN=127.0.0.1:8787
export ALMANAC_LISTEN=127.0.0.1:8788
export ALMANAC_ALERTS_REPO=fleet/ops
export ALMANAC_CONFIG=/nonexistent/almanac.toml
export ALMANAC_SANDBOX_IMAGE=localhost/almanac-fixer:test
export ALMANAC_MODE=live
`, forge.URL(), simforge.Renovate, registryURL, model.URL, secret)
	if err := os.WriteFile("fixtures.env", []byte(env), 0o600); err != nil {
		return err
	}

	f := &fixtures{forge: forge, model: model, number: number, initialHead: forge.Pull(repo, number).HeadSHA}
	controlServer, registryServer := server(f.control()), server(packages())
	served := make(chan error, 2)
	go func() { served <- controlServer.Serve(control) }()
	go func() { served <- registryServer.Serve(registry) }()
	fmt.Println("Native fixtures ready: http://127.0.0.1:8810/state; connection data in fixtures.env")

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return errors.Join(controlServer.Shutdown(shutdown), registryServer.Close())
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "almanac-demo: %v\n", err)
		os.Exit(1)
	}
}
