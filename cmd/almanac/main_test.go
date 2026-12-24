package main_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gbytes"
	"github.com/onsi/gomega/gexec"
)

// The Rust specification is crates/cli/tests/scaffold.rs.

// almanac runs the binary in dir and waits for it to exit with code.
func almanac(dir string, code int, args ...string) *gexec.Session {
	GinkgoHelper()
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	session, err := gexec.Start(cmd, GinkgoWriter, GinkgoWriter)
	Expect(err).NotTo(HaveOccurred())
	Eventually(session).Should(gexec.Exit(code))
	return session
}

// golang runs the go command in dir, from the module cache alone, and is what it printed. Any
// module the scaffold needs and does not record fails here.
func golang(dir string, args ...string) string {
	GinkgoHelper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOWORK=off")
	cmd.Stderr = GinkgoWriter
	out, err := cmd.Output()
	Expect(err).NotTo(HaveOccurred(), "go %s", strings.Join(args, " "))
	return string(out)
}

func contents(path string) string {
	GinkgoHelper()
	data, err := os.ReadFile(path)
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

var _ = Describe("The almanac command", func() {
	var dir string

	BeforeEach(func() { dir = GinkgoT().TempDir() })

	It("a new almanac builds, passes the taint rules and describes itself", func() {
		session := almanac(dir, 0, "new", "sample")
		Expect(session.Out).To(gbytes.Say(`create  sample/go.mod`))
		root := filepath.Join(dir, "sample")
		golang(root, "build", "./...")

		session = almanac(root, 0, "generate", "workflow", "watch-things")
		Expect(session.Out).To(gbytes.Say(`create  workflows/watch-things.go\n +update  workflows/workflows.go`))
		almanac(root, 0, "generate", "prompt", "reviewer")
		almanac(root, 0, "generate", "source", "tickets")
		Expect(filepath.Join(root, "prompts/reviewer.md")).To(BeARegularFile())
		Expect(filepath.Join(root, "workflows/tickets-event.go")).To(BeARegularFile())

		sample := filepath.Join(root, "sample")
		golang(root, "build", "-o", sample, ".")
		golang(root, "vet", "./...")
		golang(root, "vet", "-vettool="+vettool, "./...")

		run := func(args ...string) string {
			GinkgoHelper()
			cmd := exec.Command(sample, args...)
			cmd.Dir = root
			cmd.Env = []string{}
			cmd.Stderr = GinkgoWriter
			out, err := cmd.Output()
			Expect(err).NotTo(HaveOccurred())
			return string(out)
		}
		var manifests []map[string]any
		Expect(json.Unmarshal([]byte(run("--format", "json", "synth")), &manifests)).To(Succeed())
		Expect(manifests).To(ConsistOf(HaveKeyWithValue("workflow", "watch-things")))
		Expect(run("--format", "json", "check")).To(ContainSubstring(`"workflows":1`))

		event := filepath.Join(dir, "event.json")
		Expect(os.WriteFile(event, []byte(`{"id": "one"}`), 0o600)).To(Succeed())
		Expect(run("simulate", "watch-things.received", event, "--dry-run")).To(ContainSubstring("ran watch-things"))
	})

	It("names that mean something to Go or the DSL still build", func() {
		almanac(dir, 0, "new", "sample")
		root := filepath.Join(dir, "sample")
		// all, file and read are DSL functions, _test and _windows are file name suffixes that
		// change what Go builds, and type is a keyword.
		names := []string{"all", "file", "read", "retry-test", "on_windows", "type"}
		for _, name := range names {
			almanac(root, 0, "generate", "workflow", name)
			almanac(root, 0, "generate", "source", name)
		}
		var manifests []map[string]any
		Expect(json.Unmarshal([]byte(golang(root, "run", ".", "--format", "json", "synth")), &manifests)).To(Succeed())
		Expect(manifests).To(HaveLen(len(names)))
	})

	DescribeTable("generating outside an almanac says so",
		func(kind string) {
			session := almanac(dir, 1, "generate", kind, "x")
			Expect(session.Err).To(gbytes.Say(`almanac::scaffold::not_an_almanac`))
			Expect(os.ReadDir(dir)).To(BeEmpty())
		},
		Entry("a workflow", "workflow"),
		Entry("a prompt", "prompt"),
		Entry("a source", "source"),
	)

	It("never writes over what is there", func() {
		almanac(dir, 0, "new", "sample")
		session := almanac(dir, 1, "new", "sample")
		Expect(session.Err).To(gbytes.Say(`almanac::scaffold::exists`))

		root := filepath.Join(dir, "sample")
		for _, made := range []struct{ kind, file string }{
			{"workflow", "workflows/mine.go"},
			{"prompt", "prompts/mine.md"},
			{"source", "workflows/mine-event.go"},
		} {
			almanac(root, 0, "generate", made.kind, "mine")
			Expect(os.WriteFile(filepath.Join(root, made.file), []byte("edited"), 0o600)).To(Succeed())
			registry := contents(filepath.Join(root, "workflows/workflows.go"))
			session = almanac(root, 1, "generate", made.kind, "mine")
			Expect(session.Err).To(gbytes.Say(`almanac::scaffold::exists`))
			Expect(contents(filepath.Join(root, made.file))).To(Equal("edited"))
			Expect(contents(filepath.Join(root, "workflows/workflows.go"))).To(Equal(registry))
		}
	})

	It("a workflow it cannot register is not written", func() {
		almanac(dir, 0, "new", "sample")
		root := filepath.Join(dir, "sample")
		registry := filepath.Join(root, "workflows/workflows.go")
		Expect(os.WriteFile(registry, []byte("package workflows\n"), 0o600)).To(Succeed())
		session := almanac(root, 1, "generate", "workflow", "mine")
		Expect(session.Err).To(gbytes.Say(`almanac:register`))
		Expect(filepath.Join(root, "workflows/mine.go")).NotTo(BeAnExistingFile())
	})

	DescribeTable("refuses a name that cannot be a file and an identifier",
		func(name string) {
			session := almanac(dir, 1, "new", "--", name)
			Expect(session.Err).To(gbytes.Say(`almanac::scaffold::name`))
			Expect(os.ReadDir(dir)).To(BeEmpty())
		},
		Entry("a path", "../sample"),
		Entry("a leading digit", "1st"),
		Entry("a leading hyphen", "-sample"),
		Entry("capitals", "Sample"),
		Entry("nothing", ""),
	)

	It("needs the clone the new almanac builds against", func() {
		session := almanac(dir, 1, "new", "sample", "--library", dir)
		Expect(session.Err).To(gbytes.Say(`almanac::scaffold::library`))
		Expect(os.ReadDir(dir)).To(BeEmpty())
	})

	It("explains an error code", func() {
		session := almanac(dir, 0, "explain", "almanac::config::secret")
		Expect(session.Out).To(gbytes.Say("What to do next"))
		session = almanac(dir, 1, "explain", "nonsense")
		Expect(session.Err).To(gbytes.Say(`almanac::explain::unknown_code`))
	})

	It("says what exists when it is not understood, and help is not an error", func() {
		session := almanac(dir, 1, "frobnicate")
		Expect(session.Err).To(gbytes.Say(`almanac::usage`))
		Expect(session.Err).To(gbytes.Say(`almanac new NAME`))
		almanac(dir, 1, "generate", "workflow")
		almanac(dir, 1, "generate", "nonsense", "x")
		session = almanac(dir, 0, "--help")
		Expect(session.Out).To(gbytes.Say(`almanac new NAME`))
	})
})
