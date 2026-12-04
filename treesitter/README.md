# aspect-go-treesitter-grammars

Tree-sitter grammar cgo wrappers used by [aspect-gazelle][gazelle] language modules.

This module is intentionally minimal: it bundles each tree-sitter grammar's upstream C source
(via `http_archive`) with a thin cgo `binding.go` wrapper, exposing one `go_library` target per
grammar. Consumers depend only on the grammars they link.

The parent `treesitter` package (AST and query wrappers over the official
[`github.com/tree-sitter/go-tree-sitter`][go-tree-sitter] runtime) lives in
[aspect-build/aspect-gazelle/common/treesitter][common-tree] and is consumed as a Go module.

## Grammars

| Bazel target | Go import path | Upstream archive |
| --- | --- | --- |
| `@aspect_go_treesitter_grammars//golang` | `.../golang` | `tree-sitter/tree-sitter-go` |
| `@aspect_go_treesitter_grammars//hcl` | `.../hcl` | `tree-sitter-grammars/tree-sitter-hcl` |
| `@aspect_go_treesitter_grammars//java` | `.../java` | `tree-sitter/tree-sitter-java` |
| `@aspect_go_treesitter_grammars//json` | `.../json` | `tree-sitter/tree-sitter-json` |
| `@aspect_go_treesitter_grammars//kotlin` | `.../kotlin` | `fwcd/tree-sitter-kotlin` |
| `@aspect_go_treesitter_grammars//python` | `.../python` | `github.com/tree-sitter/tree-sitter-python` Go module |
| `@aspect_go_treesitter_grammars//ruby` | `.../ruby` | `tree-sitter/tree-sitter-ruby` |
| `@aspect_go_treesitter_grammars//rust` | `.../rust` | `tree-sitter/tree-sitter-rust` |
| `@aspect_go_treesitter_grammars//starlark` | `.../starlark` | `tree-sitter-grammars/tree-sitter-starlark` |
| `@aspect_go_treesitter_grammars//tsx` | `.../tsx` | `tree-sitter/tree-sitter-typescript` |
| `@aspect_go_treesitter_grammars//typescript` | `.../typescript` | `tree-sitter/tree-sitter-typescript` |

`http_archive` blocks are declared in this module's `MODULE.bazel`. They're fetched lazily:
depending on `//typescript` does not download `@tree-sitter-rust`.

The python grammar comes from the `github.com/tree-sitter/tree-sitter-python` Go module (via
`go_deps`) rather than an archive, so a binary that also links that module elsewhere, such as the
rules_python Gazelle plugin, holds one copy of its C symbols.

## Patches

Gazelle cannot generate working Bazel build files for two Go modules these grammars are used with,
because their cgo sources `#include` C files from directories that hold no Go code:

- `patches/go-tree-sitter-build.patch` adds the build file for the
  [`github.com/tree-sitter/go-tree-sitter`][go-tree-sitter] runtime, which parses with these grammars.
- `patches/tree-sitter-python-build.patch` adds the build files for the
  `github.com/tree-sitter/tree-sitter-python` grammar behind `//python`.

The patches are applied automatically when this module is the root (via the dev-only `go_deps`
overrides in `MODULE.bazel`). Go module overrides are only honored in the root module, so every
consumer must apply the ones it needs in its own `MODULE.bazel`.

This module is not published to the Bazel Central Registry. Add it from the source archive of a
`treesitter-v*` [GitHub release](https://github.com/aspect-build/aspect-gazelle/releases). Its
release notes give the `archive_override` with the archive's `integrity`; for a release whose notes
don't, compute it with
`echo "sha256-$(curl -fsSL <url> | openssl dgst -sha256 -binary | openssl base64 -A)"`.

```starlark
bazel_dep(name = "aspect_go_treesitter_grammars")
archive_override(
    module_name = "aspect_go_treesitter_grammars",
    integrity = "sha256-...",
    strip_prefix = "aspect-gazelle-treesitter-vX.Y.Z",
    urls = ["https://github.com/aspect-build/aspect-gazelle/releases/download/treesitter-vX.Y.Z/aspect-gazelle-treesitter-vX.Y.Z.tar.gz"],
)

go_deps = use_extension("@gazelle//:extensions.bzl", "go_deps")
go_deps.gazelle_override(
    build_file_generation = "off",
    path = "github.com/tree-sitter/go-tree-sitter",
)
go_deps.module_override(
    patch_strip = 1,
    patches = ["@aspect_go_treesitter_grammars//patches:go-tree-sitter-build.patch"],
    path = "github.com/tree-sitter/go-tree-sitter",
)

# Only when linking @aspect_go_treesitter_grammars//python.
go_deps.gazelle_override(
    build_file_generation = "off",
    path = "github.com/tree-sitter/tree-sitter-python",
)
go_deps.module_override(
    patch_strip = 1,
    patches = ["@aspect_go_treesitter_grammars//patches:tree-sitter-python-build.patch"],
    path = "github.com/tree-sitter/tree-sitter-python",
)
```

[gazelle]: https://github.com/aspect-build/aspect-gazelle
[common-tree]: https://github.com/aspect-build/aspect-gazelle/tree/main/common/treesitter
[go-tree-sitter]: https://github.com/tree-sitter/go-tree-sitter
