package netgraph

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAssemblyHasNoWayToReachTheClusterOrTheScreen(t *testing.T) {
	allowed := map[string]bool{"context": true, "slices": true, "k8s.io/apimachinery/pkg/runtime/schema": true, "github.com/vynazevedo/lazykube/internal/data": true, "github.com/vynazevedo/lazykube/internal/netpath": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); !allowed[path] {
				t.Errorf("%s importa %s", file, path)
			}
		}
	}
}
