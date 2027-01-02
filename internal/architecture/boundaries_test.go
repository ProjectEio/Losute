// Package architecture checks dependencies in all Go source variants,
// including files excluded by the host OS, without running platform code.
package architecture

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Direct dependencies across all build variants. Empty entries are leaves.
// Only the composition roots assemble platform, transport and UI packages.
var dependencies = map[string][]string{
	"cmd/losute":         {"internal/app", "internal/desktop"},
	"cmd/losute-android": {"internal/app", "internal/direct", "internal/network/inventory", "internal/vnet"},
	"internal/app": {
		"internal/desktop", "internal/direct", "internal/loopback", "internal/network/inventory",
		"internal/app/settings", "internal/profile", "internal/update", "internal/vnet",
		"pkg/tunnel", "web",
	},
	"internal/app/settings": {"internal/network/stunpool", "internal/profile", "pkg/stun"},
	"internal/desktop":      {"internal/profile"},
	"internal/profile":      {},
	"internal/update":       {},
	"internal/vnet":         {},
	"internal/loopback":     {"internal/vnet"},
	"web":                   {},

	"internal/direct": {
		"internal/direct/directory", "internal/direct/heartbeat", "internal/direct/pmtu", "internal/direct/signaling", "internal/direct/wire",
		"internal/loopback", "internal/network", "internal/network/inventory", "internal/network/portmap",
		"internal/network/stunpool", "internal/profile", "internal/tcpopen", "internal/traversal",
		"internal/vnet", "pkg/route", "pkg/stun", "pkg/tunnel",
	},
	"internal/direct/directory":  {"internal/direct/wire", "internal/profile"},
	"internal/direct/heartbeat":  {"pkg/route"},
	"internal/direct/pmtu":       {"internal/direct/wire", "pkg/route"},
	"internal/direct/signaling":  {"internal/direct/directory", "pkg/tunnel"},
	"internal/direct/wire":       {"pkg/route"},
	"internal/network":           {"internal/network/inventory", "internal/network/portmap", "internal/network/stunpool", "pkg/stun"},
	"internal/network/inventory": {},
	"internal/network/portmap":   {},
	"internal/network/stunpool":  {"internal/tcpopen", "pkg/stun"},
	"internal/tcpopen":           {"pkg/stun"},
	"internal/traversal":         {"pkg/stun"},

	"pkg/fec":                       {"pkg/fec/internal/gf256"},
	"pkg/fec/internal/gf256":        {},
	"pkg/netsim":                    {"pkg/netsim/internal/event", "pkg/route"},
	"pkg/netsim/internal/event":     {},
	"pkg/route":                     {"pkg/fec", "pkg/route/internal/bottleneck"},
	"pkg/route/internal/bottleneck": {},
	"pkg/stun":                      {},
	"pkg/tunnel":                    {},
}

func allowed(from, to string) bool {
	return slices.Contains(dependencies[from], to)
}

func TestBackendImports(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	count := 0
	seen := make(map[string]bool)
	check := func(name string) error {
		source, err := parser.ParseFile(fset, filepath.Join(root, name), nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		count++
		from := filepath.ToSlash(filepath.Dir(name))
		seen[from] = true
		if _, ok := dependencies[from]; !ok {
			t.Errorf("package %s has no dependency policy", from)
		}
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
	for pkg := range dependencies {
		if !seen[pkg] {
			t.Errorf("obsolete dependency policy for %s", pkg)
		}
	}
	t.Logf("checked %d Go files in %d packages across platforms", count, len(seen))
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
		{"internal/direct/directory", "internal/direct", false},
		{"internal/direct/directory", "internal/direct/signaling", false},
		{"internal/direct/wire", "internal/direct/directory", false},
		{"internal/app", "web", true},
		{"internal/app/settings", "internal/direct", false},
		{"internal/app/settings", "internal/app", false},
		{"internal/direct", "internal/network/stunpool", true},
		{"internal/network/inventory", "internal/direct", false},
		{"internal/network/stunpool", "internal/app", false},
		{"internal/tcpopen", "internal/network/stunpool", false},
		{"pkg/stun", "internal/direct", false},
		{"pkg/route", "pkg/fec", true},
		{"internal/direct", "web", false},
		{"internal/app", "internal/direct/wire", false},
		{"internal/direct/pmtu", "internal/direct", false},
		{"pkg/route", "pkg/netsim", false},
		{"pkg/route/internal/bottleneck", "pkg/route", false},
		{"pkg/netsim/internal/event", "pkg/route", false},
		{"internal/unknown", "internal/app", false},
	} {
		if allowed(tc.from, tc.to) != tc.want {
			t.Errorf("unexpected import policy: %+v", tc)
		}
	}
}
