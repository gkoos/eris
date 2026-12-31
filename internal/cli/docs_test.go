package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Run the offline examples directly through the CLI, without evaluating shell code.
func TestDocumentedFirstSearch(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	app := newTestApp(t)
	if err := os.Mkdir("notes", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("notes", "deploy.txt"), []byte("After deployment, run the smoke tests."), 0600); err != nil {
		t.Fatal(err)
	}
	doc := strings.ReplaceAll(string(readme), "\r\n", "\n")
	_, block, found := strings.Cut(doc, "```sh\neris index ./notes ")
	if !found {
		t.Fatal("missing first search example")
	}
	block, _, _ = strings.Cut(block, "\n```")
	for _, line := range strings.Split("eris index ./notes "+block, "\n") {
		args := strings.Fields(line)
		if len(args) < 2 || args[0] != "eris" {
			t.Fatalf("unexpected command %q", line)
		}
		out := captureStdout(t, func() {
			if exit := app.Run(args[1:]); exit != exitCodeOK {
				t.Errorf("%s exited %d", line, exit)
			}
		})
		if args[1] == "query" && !strings.Contains(out, "smoke tests") {
			t.Errorf("missing deployment note in %q", out)
		}
	}
}

func TestDocumentedFlags(t *testing.T) {
	data, err := os.ReadFile("../../docs/reference/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	app := newTestApp(t)
	registered := map[string]bool{}
	usageFlag := regexp.MustCompile("(?m)^  -([a-z][a-z0-9-]*)\\b")
	for _, command := range []string{"index", "query", "stats", "document"} {
		usage := captureStderr(t, func() {
			app.Run([]string{command, "--help"})
		})
		for _, match := range usageFlag.FindAllStringSubmatch(usage, -1) {
			registered[match[1]] = true
		}
	}
	documented := map[string]bool{}
	for _, match := range regexp.MustCompile("--([a-z][a-z0-9-]*)").FindAllStringSubmatch(string(data), -1) {
		name := match[1]
		if name == "help" || name == "version" {
			continue
		}
		documented[name] = true
		if !registered[name] {
			t.Errorf("unknown CLI reference flag --%s", name)
		}
	}
	for name := range registered {
		if !documented[name] {
			t.Errorf("missing CLI reference flag --%s", name)
		}
	}
}
