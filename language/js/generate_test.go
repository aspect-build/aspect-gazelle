package gazelle

import (
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"testing"

	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/language"
	"github.com/bazelbuild/bazel-gazelle/rule"
)

func TestGenerate(t *testing.T) {
	for _, tc := range []struct {
		pkg, from, impt string
		expected        string
	}{
		// Empty import path
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "",
			expected: "",
		},
		// Simple
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "./empty",
			expected: "empty",
		},
		{
			pkg:      "",
			from:     "from/sub.ts",
			impt:     "./empty",
			expected: "from/empty",
		},
		{
			pkg:      "foo",
			from:     "from.ts",
			impt:     "./bar",
			expected: "foo/bar",
		},
		{
			pkg:      "foo",
			from:     "from/sub.ts",
			impt:     "./bar",
			expected: "foo/from/bar",
		},
		// Absolute
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "workspace/is/common",
			expected: "workspace/is/common",
		},
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "/workspace/is/common",
			expected: "workspace/is/common",
		},
		{
			pkg:      "dont-use-me",
			from:     "from.ts",
			impt:     "workspace/is/common",
			expected: "workspace/is/common",
		},
		// Parent (..)
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "./foo/../bar",
			expected: "bar",
		},
		{
			pkg:      "",
			from:     "from/sub.ts",
			impt:     "./foo/../bar",
			expected: "from/bar",
		},
		{
			pkg:      "foo",
			from:     "from.ts",
			impt:     "../bar",
			expected: "bar",
		},
		{
			pkg:      "foo",
			from:     "from/sub.ts",
			impt:     "../bar",
			expected: "foo/bar",
		},
		{
			pkg:      "foo",
			from:     "from.ts",
			impt:     "./baz/../bar",
			expected: "foo/bar",
		},
		{
			pkg:      "foo",
			from:     "from/sub.ts",
			impt:     "./baz/../bar",
			expected: "foo/from/bar",
		},
		// Absolute parent
		{
			pkg:      "dont-use-me",
			from:     "from.ts",
			impt:     "baz/../bar",
			expected: "bar",
		},
		{
			pkg:      "dont-use-me",
			from:     "from/sub.ts",
			impt:     "baz/../bar",
			expected: "bar",
		},
		// URLs
		{
			pkg:      "dont-use-me",
			from:     "anywhere.ts",
			impt:     "https://me.com",
			expected: "https://me.com",
		},
		{
			pkg:      "dont-use-me",
			from:     "anywhere.ts",
			impt:     "http://me.com",
			expected: "http://me.com",
		},
		{
			pkg:      "dont-use-me",
			from:     "anywhere.ts",
			impt:     "anything://me",
			expected: "anything://me",
		},
		// Query params
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "./styles.css?no-inline",
			expected: "styles.css",
		},
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "./styles.css#no-inline",
			expected: "styles.css",
		},
		{
			pkg:      "",
			from:     "from.ts",
			impt:     "./styles.css?no-inline#hash",
			expected: "styles.css",
		},
		{
			pkg:      "dont-use-me",
			from:     "anywhere.ts",
			impt:     "https://me.com/file.css?no-inline",
			expected: "https://me.com/file.css",
		},
		// Bare package imports should not be resolved as relative paths
		{
			pkg:      "packages/app",
			from:     "packages/app/src/component.tsx",
			impt:     "react",
			expected: "react",
		},
		{
			pkg:      "packages/app",
			from:     "packages/app/src/component.tsx",
			impt:     "lodash",
			expected: "lodash",
		},
		{
			pkg:      "packages/app",
			from:     "packages/app/src/component.tsx",
			impt:     "@scope/package",
			expected: "@scope/package",
		},
	} {
		desc := fmt.Sprintf("toImportSpecPath(%s, %s, %s)", tc.pkg, tc.from, tc.impt)

		t.Run(desc, func(t *testing.T) {
			importPath := toImportSpecPath("", path.Join(tc.pkg, tc.from), tc.impt)

			if !reflect.DeepEqual(importPath, tc.expected) {
				t.Errorf("toImportSpecPath('%s', '%s', '%s'): \nactual:   %s\nexpected:  %s\n", tc.pkg, tc.from, tc.impt, importPath, tc.expected)
			}
		})
	}

	// Edge cases for the importDir optimization (strings.LastIndex-based directory extraction)
	t.Run("toImportSpecPath importDir edge cases", func(t *testing.T) {
		for _, tc := range []struct {
			from, impt string
			expected   string
		}{
			// No slash in importFrom — directory portion is empty
			{from: "file.ts", impt: "./foo", expected: "foo"},
			{from: "file.ts", impt: "bar", expected: "bar"},

			// Deep nesting
			{from: "deep/nested/dir/file.ts", impt: "../sibling", expected: "deep/nested/sibling"},
			{from: "a/b/c.ts", impt: "../../x", expected: "x"},

			// importPath with multiple parent traversals
			{from: "a/b/c/d.ts", impt: "../../../root", expected: "root"},
			{from: "a/b/c/d.ts", impt: "./local", expected: "a/b/c/local"},

			// Dot-only import
			{from: "a/b.ts", impt: ".", expected: "a"},
			{from: "a/b.ts", impt: "..", expected: "."},
		} {
			desc := fmt.Sprintf("toImportSpecPath(from=%s, impt=%s)", tc.from, tc.impt)
			t.Run(desc, func(t *testing.T) {
				actual := toImportSpecPath("", tc.from, tc.impt)
				if actual != tc.expected {
					t.Errorf("toImportSpecPath('', %q, %q):\n\tactual:   %s\n\texpected: %s", tc.from, tc.impt, actual, tc.expected)
				}
			})
		}
	})

	t.Run("toImportPaths", func(t *testing.T) {
		// Traditional [.d].ts[x] don't require an extension. A transpiled source is
		// also importable by its own spelling, a declaration file never is.
		assertImports(t, "bar.ts", []string{"bar", "bar.ts", "bar.d.ts", "bar.js"})
		assertImports(t, "bar.tsx", []string{"bar", "bar.tsx", "bar.d.ts", "bar.js"})
		assertImports(t, "bar.d.ts", []string{"bar", "bar.d.ts", "bar.js"})
		assertImports(t, "foo/bar.ts", []string{"foo/bar", "foo/bar.ts", "foo/bar.d.ts", "foo/bar.js"})
		assertImports(t, "foo/bar.tsx", []string{"foo/bar", "foo/bar.tsx", "foo/bar.d.ts", "foo/bar.js"})
		assertImports(t, "foo/bar.d.ts", []string{"foo/bar", "foo/bar.d.ts", "foo/bar.js"})

		// Traditional [.d].ts[x] index files
		assertImports(t, "bar/index.ts", []string{"bar/index", "bar/index.ts", "bar/index.d.ts", "bar/index.js", "bar"})
		assertImports(t, "bar/index.d.ts", []string{"bar/index", "bar/index.d.ts", "bar/index.js", "bar"})
		assertImports(t, "bar/index.tsx", []string{"bar/index", "bar/index.tsx", "bar/index.d.ts", "bar/index.js", "bar"})

		// .jsx is transpiled to .js + .d.ts like .tsx
		assertImports(t, "bar.jsx", []string{"bar", "bar.jsx", "bar.d.ts", "bar.js"})
		assertImports(t, "foo/bar.jsx", []string{"foo/bar", "foo/bar.jsx", "foo/bar.d.ts", "foo/bar.js"})
		assertImports(t, "bar/index.jsx", []string{"bar/index", "bar/index.jsx", "bar/index.d.ts", "bar/index.js", "bar"})

		// .mjs and .cjs files require an extension
		assertImports(t, "bar.mts", []string{"bar.mts", "bar.mjs", "bar.d.mts"})
		assertImports(t, "bar/index.mts", []string{"bar/index.mts", "bar/index.mjs", "bar/index.d.mts", "bar"})
		assertImports(t, "bar.d.mts", []string{"bar.d.mts", "bar.mjs"})
		assertImports(t, "bar.cts", []string{"bar.cts", "bar.cjs", "bar.d.cts"})
		assertImports(t, "bar/index.cts", []string{"bar/index.cts", "bar/index.cjs", "bar/index.d.cts", "bar"})

		// Plain JavaScript is importable by its own spelling only
		assertImports(t, "bar.js", []string{"bar", "bar.js"})
		assertImports(t, "bar.mjs", []string{"bar.mjs"})
		assertImports(t, "bar.d.cts", []string{"bar.d.cts", "bar.cjs"})
	})

	// Test bare paths with absolutePathBase (used for new URL() imports)
	t.Run("toImportSpecPath bare paths with absolutePathBase", func(t *testing.T) {
		for _, tc := range []struct {
			pkg, from, impt string
			expected        string
		}{
			{
				pkg:      "",
				from:     "from.ts",
				impt:     "asset.png",
				expected: "asset.png",
			},
			{
				pkg:      "",
				from:     "sub/from.ts",
				impt:     "asset.png",
				expected: "sub/asset.png",
			},
			{
				pkg:      "foo",
				from:     "sub/from.ts",
				impt:     "./asset.png",
				expected: "foo/sub/asset.png",
			},
			{
				pkg:      "foo",
				from:     "sub/from.ts",
				impt:     "/asset.png",
				expected: "foo/sub/asset.png",
			},
			{
				pkg:      "foo",
				from:     "sub/from.ts",
				impt:     "asset.png",
				expected: "foo/sub/asset.png",
			},
			{
				pkg:      "",
				from:     "from.ts",
				impt:     "asset.png?no-inline",
				expected: "asset.png",
			},
			{
				pkg:      "",
				from:     "from.ts",
				impt:     "https://me.com/asset.png",
				expected: "https://me.com/asset.png",
			},
		} {
			desc := fmt.Sprintf("toImportSpecPath(%s, %s, %s) bare path", tc.pkg, tc.from, tc.impt)
			t.Run(desc, func(t *testing.T) {
				// Using "." as absolutePathBase triggers bare path handling (treats bare paths as relative)
				importPath := toImportSpecPath(".", path.Join(tc.pkg, tc.from), tc.impt)

				if !reflect.DeepEqual(importPath, tc.expected) {
					t.Errorf("toImportSpecPath(\".\", '%s', '%s') : \nactual:    %s\nexpected:  %s\n", path.Join(tc.pkg, tc.from), tc.impt, importPath, tc.expected)
				}
			})
		}
	})

	// Test absolute paths with absolutePathBase (used for JSX <img src="/..."> imports)
	t.Run("toImportSpecPath absolute paths with absolutePathBase", func(t *testing.T) {
		for _, tc := range []struct {
			base, from, impt string
			expected         string
		}{
			// Absolute path resolved relative to base (package.json location)
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/images/logo.png",
				expected: "packages/app/images/logo.png",
			},
			// Absolute path under nested directory resolved relative to base
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/sub/images/logo.png",
				expected: "packages/app/sub/images/logo.png",
			},
			// Absolute path from nested subdirectory
			{
				base:     "packages/app",
				from:     "packages/app/src/deep/nested/component.tsx",
				impt:     "/assets/video.mp4",
				expected: "packages/app/assets/video.mp4",
			},
			// Absolute path with query param (should be stripped)
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/images/logo.png?v=1",
				expected: "packages/app/images/logo.png",
			},
			// Absolute path with query and hash (should be stripped)
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/images/logo.png?inline#hash",
				expected: "packages/app/images/logo.png",
			},
			// Absolute path with hash (should be stripped)
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/images/logo.png#section",
				expected: "packages/app/images/logo.png",
			},
			// Absolute path with parent segments (should be cleaned)
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "/images/../logo.png",
				expected: "packages/app/logo.png",
			},
			// Relative path still resolves relative to source file, not base
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "./local.png",
				expected: "packages/app/src/local.png",
			},
			// Relative path with ..
			{
				base:     "packages/app",
				from:     "packages/app/src/deep/component.tsx",
				impt:     "../images/logo.png",
				expected: "packages/app/src/images/logo.png",
			},
			// Root-level base
			{
				base:     "",
				from:     "src/component.tsx",
				impt:     "/images/logo.png",
				expected: "images/logo.png",
			},
			// URL should pass through unchanged
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "https://example.com/image.png",
				expected: "https://example.com/image.png",
			},
			// Bare package imports should not be resolved as relative paths
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "react",
				expected: "react",
			},
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "lodash",
				expected: "lodash",
			},
			{
				base:     "packages/app",
				from:     "packages/app/src/component.tsx",
				impt:     "@scope/package",
				expected: "@scope/package",
			},
		} {
			desc := fmt.Sprintf("toImportSpecPath(base=%s, from=%s, impt=%s)", tc.base, tc.from, tc.impt)
			t.Run(desc, func(t *testing.T) {
				importPath := toImportSpecPath(tc.base, tc.from, tc.impt)

				if !reflect.DeepEqual(importPath, tc.expected) {
					t.Errorf("toImportSpecPath('%s', '%s', '%s') : \nactual:    %s\nexpected:  %s\n", tc.base, tc.from, tc.impt, importPath, tc.expected)
				}
			})
		}
	})
}

func TestSrcsArePinned(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want bool
	}{
		{
			name: "missing srcs: not pinned",
			src:  `ts_project(name="r")`,
			want: false,
		},
		{
			name: "plain list: not pinned",
			src:  `ts_project(name="r", srcs=["a.ts"])`,
			want: false,
		},
		{
			name: "per-entry keep: not pinned (handled separately)",
			src:  `ts_project(name="r", srcs=["a.ts"  # keep` + "\n])",
			want: false,
		},
		{
			name: "keep suffix on assignment line: pinned",
			src:  "ts_project(\n  name=\"r\",\n  srcs=[\"a.ts\"],  # keep\n)\n",
			want: true,
		},
		{
			name: "keep: <reason> on assignment line: pinned",
			src:  "ts_project(\n  name=\"r\",\n  srcs=[\"a.ts\"],  # keep: generated list\n)\n",
			want: true,
		},
		{
			name: "keep before assignment: pinned",
			src:  "ts_project(\n  name=\"r\",\n  # keep\n  srcs=[\"a.ts\"],\n)\n",
			want: true,
		},
		{
			name: "keep between `=` and list (attaches to RHS): not pinned — gazelle drops this comment on write, so honoring it would be non-idempotent",
			src:  "ts_project(\n  name=\"r\",\n  srcs =\n      # keep\n      [\"a.ts\"],\n)\n",
			want: false,
		},
		{
			name: "glob: pinned",
			src:  `ts_project(name="r", srcs=glob(["*.ts"]))`,
			want: true,
		},
		{
			name: "list + glob: pinned",
			src:  `ts_project(name="r", srcs=["a.ts"] + glob(["*.ts"]))`,
			want: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := rule.LoadData("BUILD.bazel", "", []byte(tc.src))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(f.Rules) != 1 {
				t.Fatalf("expected 1 rule, got %d", len(f.Rules))
			}
			if got := srcsArePinned(f.Rules[0]); got != tc.want {
				t.Errorf("srcsArePinned = %v, want %v", got, tc.want)
			}
		})
	}
}

// Every extension the generator transpiles must have an explicit js+dts mapping,
// otherwise it falls through to the "Unknown extension" branch.
func TestTranspiledExtsAreMapped(t *testing.T) {
	for _, ext := range []string{".ts", ".tsx", ".jsx", ".cts", ".mts", ".js", ".cjs", ".mjs", ".json", ".png"} {
		t.Run(ext, func(t *testing.T) {
			transpiled := isTranspiledSourceFileExt(ext)

			if _, known := dtsExt(ext); known != transpiled {
				t.Errorf("dtsExt(%q) known = %v, want %v (isTranspiledSourceFileExt)", ext, known, transpiled)
			}

			// Non-transpiled source and data files still have a known js extension.
			wantJs := transpiled || isSourceFileExt(ext) || isDataFileExt(ext)
			if _, known := jsExt(ext); known != wantJs {
				t.Errorf("jsExt(%q) known = %v, want %v", ext, known, wantJs)
			}
		})
	}
}

func assertImports(t *testing.T, p string, expected []string) {
	actual := slices.Collect(toImportPaths(p))

	// Order doesn't matter so sort to ignore order
	slices.Sort(actual)
	slices.Sort(expected)

	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("toImportPaths('%s'): \nactual:   %s\nexpected:  %s\n", p, actual, expected)
	}
}

func TestPackageScopeDir(t *testing.T) {
	for _, tc := range []struct {
		name       string
		registered []string
		input      string
		wantDir    string
		wantOk     bool
	}{
		{"empty input with no registrations", nil, "", "", false},
		{"empty input finds root", []string{""}, "", "", true},
		{"single segment finds root ancestor", []string{""}, "a", "", true},
		{"single segment with no registration", nil, "a", "", false},
		{"self is its own scope", []string{"a"}, "a", "a", true},
		{"nested finds nearest ancestor", []string{"a"}, "a/b/c", "a", true},
		{"nested skips unregistered levels", []string{""}, "a/b/c", "", true},
		{"nested prefers closer ancestor", []string{"", "a/b"}, "a/b/c", "a/b", true},
		{"self preferred over ancestor", []string{"", "a/b/c"}, "a/b/c", "a/b/c", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packageJsonDirs := make(map[string]struct{}, len(tc.registered))
			for _, r := range tc.registered {
				packageJsonDirs[r] = struct{}{}
			}
			ts := &typeScriptLang{packageJsonDirs: packageJsonDirs}

			gotDir, gotOk := ts.packageScopeDir(tc.input)
			if gotDir != tc.wantDir || gotOk != tc.wantOk {
				t.Errorf("packageScopeDir(%q) = (%q, %v); want (%q, %v)",
					tc.input, gotDir, gotOk, tc.wantDir, tc.wantOk)
			}
		})
	}
}

func TestPackageFile(t *testing.T) {
	args := language.GenerateArgs{Rel: "pkg", Config: &config.Config{}}
	for _, tc := range []struct {
		in                  string
		name                string
		inPackage, mainRepo bool
	}{
		{in: "logo.svg", name: "logo.svg", inPackage: true, mainRepo: true},
		{in: "sub/logo.svg", name: "sub/logo.svg", inPackage: true, mainRepo: true},
		{in: "@icons/logo.svg", name: "@icons/logo.svg", inPackage: true, mainRepo: true},
		{in: ":logo.svg", name: "logo.svg", inPackage: true, mainRepo: true},
		{in: ":é.svg", name: "é.svg", inPackage: true, mainRepo: true},
		{in: "//pkg:logo.svg", name: "logo.svg", inPackage: true, mainRepo: true},
		{in: "//pkg", name: "pkg", inPackage: true, mainRepo: true},
		{in: "@//pkg:logo.svg", name: "logo.svg", inPackage: true, mainRepo: true},
		{in: "@@//pkg:logo.svg", name: "logo.svg", inPackage: true, mainRepo: true},
		{in: "@main//pkg:logo.svg", name: "logo.svg", inPackage: true, mainRepo: false},
		{in: "@@main//pkg:logo.svg", name: "logo.svg", inPackage: true, mainRepo: false},
		{in: "//other:logo.svg", name: "logo.svg", inPackage: false, mainRepo: true},
		{in: "//pkg/sub:logo.svg", name: "logo.svg", inPackage: false, mainRepo: true},
		{in: "@other//:logo.svg", name: "logo.svg", inPackage: false, mainRepo: false},
	} {
		t.Run(tc.in, func(t *testing.T) {
			name, inPackage, mainRepo := packageFile(args, tc.in)
			if name != tc.name || inPackage != tc.inPackage || mainRepo != tc.mainRepo {
				t.Errorf("packageFile(%q) = (%q, %v, %v), want (%q, %v, %v)",
					tc.in, name, inPackage, mainRepo, tc.name, tc.inPackage, tc.mainRepo)
			}
		})
	}
}

func TestPinnedSrcFiles(t *testing.T) {
	args := language.GenerateArgs{Rel: "", Config: &config.Config{}}
	for _, tc := range []struct {
		name string
		srcs string
		want []string
	}{
		{name: "list", srcs: `["a.d.ts", ":b.svg", "//:c.svg"]`, want: []string{"a.d.ts", "b.svg", "c.svg"}},
		{name: "concatenation and parentheses", srcs: `(["a.d.ts"] + (["b.svg"])) + select({"//conditions:default": ["c.svg"]})`, want: []string{"a.d.ts", "b.svg"}},
		{name: "glob holds nothing", srcs: `glob(["*.svg"])`, want: nil},
		{name: "variable holds nothing", srcs: `SRCS`, want: nil},
		{name: "repetition holds nothing", srcs: `["a.svg"] * 1`, want: nil},
		{name: "non-string entry holds nothing", srcs: `["a" + ".svg"]`, want: nil},
		{name: "named repository holds nothing", srcs: `["@main//:a.svg"]`, want: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, err := rule.LoadData("BUILD.bazel", "", []byte("js_library(name = \"r\", srcs = "+tc.srcs+")"))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got := slices.Sorted(maps.Keys(pinnedSrcFiles(args, f.Rules[0])))
			if !slices.Equal(got, tc.want) {
				t.Errorf("pinnedSrcFiles(%s) = %v, want %v", tc.srcs, got, tc.want)
			}
		})
	}
}
