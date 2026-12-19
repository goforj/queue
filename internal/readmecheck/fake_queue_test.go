package readmecheck

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFakeQueueExamples runs the README snippets that need a real testing.T.
// The standalone example generator deliberately skips test-only snippets.
func TestFakeQueueExamples(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	var source strings.Builder
	source.WriteString(`package queue_test

import (
	"context"
	"errors"
	"testing"

	"goforj.dev/queue"
)
`)
	for _, name := range []string{"FailNext", "Queue", "Registrar", "RequirePayload", "Run"} {
		_, after, found := strings.Cut(string(readme), "</a>FakeQueue."+name+"\n")
		if !found {
			t.Fatalf("missing FakeQueue.%s section", name)
		}
		section, _, _ := strings.Cut(after, "\n#### ")
		_, body, _ := strings.Cut(section, "```go\n")
		code, _, closed := strings.Cut(body, "\n```")
		if !closed || !strings.Contains(code, "."+name+"(") {
			t.Fatalf("FakeQueue.%s needs an example that calls the method", name)
		}
		fmt.Fprintf(&source, "\n// Test%s checks the rendered example.\nfunc Test%s(t *testing.T) {\n%s\n}\n", name, name, code)
	}
	path := filepath.Join(t.TempDir(), "examples_test.go")
	if err := os.WriteFile(path, []byte(source.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.CommandContext(t.Context(), "go", "test", path).CombinedOutput(); err != nil {
		t.Fatalf("run fake examples: %v\n%s", err, output)
	}
}
