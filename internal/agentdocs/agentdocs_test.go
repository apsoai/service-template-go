//go:build templatecheck

// Package agentdocs checks the agent guidance files shipped at the template root.
// Run with: go test -tags templatecheck ./internal/agentdocs/
package agentdocs

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const root = "../.."

var guidanceFiles = []string{"AGENTS.md", "CLAUDE.md", ".github/copilot-instructions.md"}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(b)
}

func mustContain(t *testing.T, name, want string) {
	t.Helper()
	if !strings.Contains(read(t, name), want) {
		t.Errorf("%s does not contain %q", name, want)
	}
}

func noneContain(t *testing.T, bad string, collapse bool) {
	t.Helper()
	for _, f := range guidanceFiles {
		s := read(t, f)
		if collapse {
			s = strings.Join(strings.Fields(s), " ")
		}
		if strings.Contains(s, bad) {
			t.Errorf("%s contains %q", f, bad)
		}
	}
}

func gitLsFiles(t *testing.T, path string) string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "--", path)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files %s: %v", path, err)
	}
	return strings.TrimSpace(string(out))
}

// layoutPaths returns the paths in the first fenced block under "## Layout".
// A top-level line names one path (its first field); an indented line names
// paths under the last top-level path.
func layoutPaths(t *testing.T, doc string) []string {
	t.Helper()
	_, after, ok := strings.Cut(doc, "\n## Layout\n")
	if !ok {
		t.Fatal("AGENTS.md has no \"## Layout\" section")
	}
	parts := strings.SplitN(after, "```", 3)
	if len(parts) < 3 {
		t.Fatal("no fenced block under ## Layout")
	}
	var paths []string
	parent := ""
	for _, line := range strings.Split(parts[1], "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if line[0] == ' ' {
			for _, f := range fields {
				paths = append(paths, parent+f)
			}
			continue
		}
		parent = fields[0]
		paths = append(paths, parent)
	}
	return paths
}

func TestGuidanceFiles(t *testing.T) {
	t.Run("[5.1] the template ships the three guidance files", func(t *testing.T) {
		for _, f := range guidanceFiles {
			if _, err := os.Stat(filepath.Join(root, f)); err != nil {
				t.Errorf("%s missing: %v", f, err)
			}
		}
	})

	t.Run("[5.2] CLAUDE.md and the Copilot instructions point to AGENTS.md", func(t *testing.T) {
		mustContain(t, "CLAUDE.md", "AGENTS.md")
		mustContain(t, ".github/copilot-instructions.md", "AGENTS.md")
		if n := len(strings.Split(strings.TrimRight(read(t, "CLAUDE.md"), "\n"), "\n")); n > 30 {
			t.Errorf("CLAUDE.md has %d lines, want at most 30", n)
		}
	})

	t.Run("[5.3] AGENTS.md names only paths that exist in this template", func(t *testing.T) {
		paths := layoutPaths(t, read(t, "AGENTS.md"))
		if len(paths) == 0 {
			t.Fatal("no paths found under ## Layout")
		}
		for _, p := range paths {
			if gitLsFiles(t, p) == "" {
				t.Errorf("layout path %q is not tracked", p)
			}
		}
		rc := read(t, ".apsorc")
		for _, re := range []string{`"rootFolder"\s*:\s*"\."`, `"autogenFolder"\s*:\s*"autogen"`} {
			if !regexp.MustCompile(re).MatchString(rc) {
				t.Errorf(".apsorc does not match %s", re)
			}
		}
	})

	t.Run("[5.4] no guidance file names a CLI flag that does not exist", func(t *testing.T) {
		noneContain(t, "apso migrate --apply", false)
		mustContain(t, "AGENTS.md", "make migrate-up")
		if !regexp.MustCompile(`(?m)^migrate-up:`).MatchString(read(t, "Makefile")) {
			t.Error("Makefile does not define the target migrate-up")
		}
	})

	t.Run("[5.5] no guidance file says autogen is deleted on generate", func(t *testing.T) {
		noneContain(t, "deleted and rewritten", true)
		mustContain(t, "AGENTS.md", "overwritten")
		mustContain(t, "CLAUDE.md", "overwritten")
	})

	t.Run("[5.6] no guidance file links to the dead rules URL", func(t *testing.T) {
		noneContain(t, "docs.apso.ai/rules", false)
		for _, f := range guidanceFiles {
			mustContain(t, f, "https://docs.apso.ai/agents/rules")
		}
	})

	t.Run("[5.7] the guidance files contain no em dash", func(t *testing.T) {
		noneContain(t, "\u2014", false)
	})

	t.Run("[5.8] the template does not track a Cursor rules copy", func(t *testing.T) {
		if out := gitLsFiles(t, ".cursor"); out != "" {
			t.Errorf("git ls-files .cursor printed %q", out)
		}
	})

	t.Run("[5.9] the scopeBy rule states the real Go status", func(t *testing.T) {
		mustContain(t, "AGENTS.md", "scopeBy")
		mustContain(t, "AGENTS.md", "handlers.Scoped")
		mustContain(t, "AGENTS.md", "apsoai/cli#156")
		if strings.Contains(read(t, "AGENTS.md"), "enforced structurally") {
			t.Error("AGENTS.md contains \"enforced structurally\"")
		}
	})

	t.Run("[5.10] AGENTS.md links the .apsorc reference and the full MCP tool list", func(t *testing.T) {
		mustContain(t, "AGENTS.md", "https://docs.apso.ai/reference/apsorc")
		for _, s := range []string{"design_schema", "validate_schema", "scaffold_api", "setup_auth", "start_dev_server", "deploy_api", "diagnose", "report_issue", "apso://current-schema"} {
			mustContain(t, "AGENTS.md", s)
		}
	})
}
