package main

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"text/template"

	"golang.org/x/mod/modfile"

	"github.com/ivy/almanac/diag"
)

// libraryModule is the module an almanac imports.
const libraryModule = "github.com/ivy/almanac"

// registryPath lists an almanac's workflows. A directory that has it is an almanac.
const registryPath = "workflows/workflows.go"

// registerMark is the line in registryPath that a new workflow goes above.
const registerMark = "// almanac:register"

//go:embed templates
var embedded embed.FS

var templates = template.Must(template.New("").Option("missingkey=error").ParseFS(embedded, "templates/*.tmpl"))

// nameShape is a name that works as a file, part of a Go identifier, a workflow's name and an
// event's kind.
var nameShape = regexp.MustCompile(`^[a-z][a-z0-9]*([_-][a-z0-9]+)*$`)

// name is one thing's name in the forms the templates write.
type name struct {
	// Kebab is the name with hyphens. Files are named with it too: Go reads an ending such as
	// _test or _windows as an instruction, and a hyphenated one as nothing.
	Kebab string
	// Exported and Unexported start its Go identifiers. Every template adds a suffix, so none
	// is a keyword or one of the DSL's own names.
	Exported, Unexported string
}

func parseName(given string) (name, error) {
	if !nameShape.MatchString(given) {
		return name{}, diag.ScaffoldName(given)
	}
	n := name{Kebab: strings.ReplaceAll(given, "_", "-")}
	for _, word := range strings.Split(n.Kebab, "-") {
		n.Exported += strings.ToUpper(word[:1]) + word[1:]
	}
	n.Unexported = strings.ToLower(n.Exported[:1]) + n.Exported[1:]
	return n, nil
}

// clone is the clone of Almanac this command was built from, or empty when the build did not
// record it, as with -trimpath.
func clone() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(file) {
		return ""
	}
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// scaffold writes files and says so on out.
type scaffold struct{ out io.Writer }

// create makes an almanac in a new directory called given, built against library.
func (s scaffold) create(given, library string) error {
	n, err := parseName(given)
	if err != nil {
		return err
	}
	module, sums, err := moduleFiles(n.Kebab, library)
	if err != nil {
		return err
	}
	// Mkdir refuses a directory that exists, so two runs cannot both write one.
	if err := os.Mkdir(given, 0o755); err != nil {
		return failed(given, err)
	}
	for _, dir := range []string{"prompts", "workflows"} {
		if err := os.Mkdir(filepath.Join(given, dir), 0o755); err != nil {
			return failed(filepath.Join(given, dir), err)
		}
	}
	for _, file := range []struct {
		path    string
		content []byte
	}{{"go.mod", module}, {"go.sum", sums}} {
		if err := s.write(filepath.Join(given, file.path), file.content); err != nil {
			return err
		}
	}
	for _, file := range []struct{ path, template string }{
		{"almanac.toml", "almanac.toml.tmpl"},
		{".env.example", "env.example.tmpl"},
		{".gitignore", "gitignore.tmpl"},
		{"main.go", "main.go.tmpl"},
		{"providers.go", "providers.go.tmpl"},
		{"prompts/prompts.go", "prompts.go.tmpl"},
		{registryPath, "workflows.go.tmpl"},
	} {
		if err := s.fill(filepath.Join(given, file.path), file.template, n); err != nil {
			return err
		}
	}
	return nil
}

// workflow adds a workflow and registers it.
func (s scaffold) workflow(given string) error {
	n, err := parseName(given)
	if err != nil {
		return err
	}
	registry, err := readRegistry()
	if err != nil {
		return err
	}
	if !bytes.Contains(registry, []byte(registerMark)) {
		return diag.NotAnAlmanac(fmt.Sprintf("%s has no `%s` line", registryPath, registerMark),
			fmt.Sprintf("put `%s` back on a line of its own at the end of the list of models", registerMark))
	}
	if err := s.fill("workflows/"+n.Kebab+".go", "workflow.go.tmpl", n); err != nil {
		return err
	}
	registry = bytes.Replace(registry, []byte(registerMark), []byte(n.Exported+"Model,\n\t"+registerMark), 1)
	if formatted, err := format.Source(registry); err == nil {
		registry = formatted
	}
	if err := os.WriteFile(registryPath, registry, 0o644); err != nil {
		return failed(registryPath, err)
	}
	s.say("update", registryPath)
	return nil
}

// prompt adds a prompt.
func (s scaffold) prompt(given string) error { return s.add(given, "prompts/%s.md", "prompt.md.tmpl") }

// source adds an event and registers it in the vocabulary.
func (s scaffold) source(given string) error {
	return s.add(given, "workflows/%s-event.go", "source.go.tmpl")
}

// add fills in one file of the almanac in the current directory. Path has a verb for the name.
func (s scaffold) add(given, path, from string) error {
	n, err := parseName(given)
	if err != nil {
		return err
	}
	if _, err := readRegistry(); err != nil {
		return err
	}
	return s.fill(fmt.Sprintf(path, n.Kebab), from, n)
}

func readRegistry() ([]byte, error) {
	registry, err := os.ReadFile(registryPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, diag.NotAnAlmanac("there is no "+registryPath+" here",
			"run this in the directory `almanac new` made, or run `almanac new NAME` first")
	}
	if err != nil {
		return nil, failed(registryPath, err)
	}
	return registry, nil
}

func (s scaffold) fill(path, from string, n name) error {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, from, n); err != nil {
		return err
	}
	content := b.Bytes()
	if filepath.Ext(path) == ".go" {
		var err error
		if content, err = format.Source(content); err != nil {
			return fmt.Errorf("%s: %w", from, err)
		}
	}
	return s.write(path, content)
}

// write makes a file, and never writes over one.
func (s scaffold) write(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return failed(path, err)
	}
	_, err = file.Write(content)
	if err := errors.Join(err, file.Close()); err != nil {
		return failed(path, err)
	}
	s.say("create", path)
	return nil
}

func (s scaffold) say(did, path string) {
	_, _ = fmt.Fprintf(s.out, "%12s  %s\n", did, filepath.ToSlash(path))
}

func failed(path string, err error) error {
	if errors.Is(err, fs.ErrExist) {
		return diag.ScaffoldExists(path)
	}
	return diag.ScaffoldWrite(path, err)
}

// moduleFiles is the go.mod and go.sum of a module that builds against the clone at library.
// Both start from the clone's own, so the almanac builds with the versions Almanac was tested
// with, and needs no `go mod tidy` first.
func moduleFiles(module, library string) (mod, sums []byte, err error) {
	if library == "" {
		return nil, nil, diag.NoLibrary("this command was built without the path of its clone", nil)
	}
	library, err = filepath.Abs(library)
	if err != nil {
		return nil, nil, diag.NoLibrary("the clone has no absolute path", err)
	}
	path := filepath.Join(library, "go.mod")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, diag.NoLibrary("there is no clone of Almanac at "+library, err)
	}
	file, err := modfile.Parse(path, data, nil)
	if err != nil {
		return nil, nil, diag.NoLibrary(path+" cannot be read as a Go module", err)
	}
	if file.Module == nil || file.Module.Mod.Path != libraryModule {
		return nil, nil, diag.NoLibrary(path+" is not Almanac's", nil)
	}
	sums, err = os.ReadFile(filepath.Join(library, "go.sum"))
	if err != nil {
		return nil, nil, diag.NoLibrary("the clone at "+library+" has no go.sum", err)
	}
	// The version is a placeholder: the replacement is what is built.
	const unversioned = "v0.0.0-00010101000000-000000000000"
	if err := errors.Join(
		file.AddModuleStmt(module),
		file.AddRequire(libraryModule, unversioned),
		file.AddReplace(libraryModule, "", library, ""),
	); err != nil {
		return nil, nil, err
	}
	mod, err = file.Format()
	return mod, sums, err
}
