// Package architecture checks dependencies in all Go source variants,
// including files excluded by the host OS, without running platform code.
package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Internal packages are implementation details. Public protocols may
// depend on one another but cannot pull in the dashboard or platform code.
func allowed(from, to string) bool {
	switch {
	case strings.HasPrefix(to, "cmd/"), from == "web":
		return false
	case strings.HasPrefix(from, "cmd/"):
		return true
	case strings.HasPrefix(from, "pkg/"):
		return strings.HasPrefix(to, "pkg/")
	case from == "internal/app":
		return true
	case to == "internal/app" || to == "web":
		return false
	}
	switch from {
	case "internal/network":
		return strings.HasPrefix(to, "internal/network/") || to == "pkg/stun"
	case "internal/direct/wire", "internal/direct/heartbeat":
		return to == "pkg/route"
	case "internal/direct/signaling":
		return to == "pkg/tunnel"
	case "internal/network/inventory", "internal/network/portmap":
		return false
	case "internal/tcpopen", "internal/traversal":
		return to == "pkg/stun"
	case "internal/network/stunpool":
		return to == "internal/tcpopen" || to == "pkg/stun"
	default:
		return true
	}
}

func TestBackendImports(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	count := 0
	check := func(name string) error {
		source, err := parser.ParseFile(fset, filepath.Join(root, name), nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		count++
		from := filepath.ToSlash(filepath.Dir(name))
		for _, spec := range source.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if to, local := strings.CutPrefix(path, "losute/"); local && !allowed(from, to) {
				t.Errorf("%s: %s must not import %s", fset.Position(spec.Pos()), from, to)
			}
		}
		return nil
	}
	for _, tree := range []string{"cmd", "internal", "pkg", "web"} {
		err := fs.WalkDir(os.DirFS(root), tree, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if tree == "web" && name != "web" || entry.Name() == "testdata" {
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			return check(name)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("checked %d Go files across platforms", count)
}

func TestBoundaryExamples(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"cmd/losute-android", "internal/app", true},
		{"internal/network", "internal/network/stunpool", true},
		{"internal/network", "internal/direct", false},
		{"internal/network/portmap", "internal/network/inventory", false},
		{"internal/direct/heartbeat", "internal/direct", false},
		{"internal/direct/wire", "pkg/route", true},
		{"internal/direct/signaling", "internal/direct", false},
		{"internal/app", "web", true},
		{"internal/direct", "internal/network/stunpool", true},
		{"internal/network/inventory", "internal/direct", false},
		{"internal/network/stunpool", "internal/app", false},
		{"internal/tcpopen", "internal/network/stunpool", false},
		{"pkg/stun", "internal/direct", false},
		{"pkg/route", "pkg/fec", true},
		{"internal/direct", "web", false},
	} {
		if allowed(tc.from, tc.to) != tc.want {
			t.Errorf("unexpected import policy: %+v", tc)
		}
	}
}
