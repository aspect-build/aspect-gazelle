# JavaScript/TypeScript Gazelle Language

This package is a [Gazelle](https://github.com/bazelbuild/bazel-gazelle) `Language` implementation for [rules_js](https://github.com/aspect-build/rules_js) and [rules_ts](https://github.com/aspect-build/rules_ts).

> [!NOTE]
> The `aspect_gazelle_js` module is only needed when **building the Gazelle binary from source**. If you use [`aspect_gazelle_prebuilt`](../../prebuilt/), this language is already compiled into the prebuilt binary and no other `aspect_gazelle_*` module is required — the directives documented below work the same either way.

## Rules

Generated targets include:

- `ts_project` or `js_library` targets for source, tests and custom targets
- `ts_config` targets for `tsconfig.json` files
- `npm_package` or `js_library` targets for npm packages
- `npm_link_all_packages` for linking npm dependencies

By default source targets are generated for tests and library targets. Source globs can be configured using `js_[test_]files glob` directives. Additional custom targets can be generated using the `js_[test_]files target_name glob` directives.

If a `package.json` file exists declaring npm dependencies, a `npm_link_all_packages` target
is generated for declaring depending on individual NPM packages.

If the `package.json` is a pnpm workspace project a `npm_package` or `js_library` target will be generated for the package, the target type may be configured using the `js_package_rule_kind` directive.

Finally, the `import` statements in the source files are parsed, and dependencies are added to the `deps` attribute of the appropriate
`ts_project` target which the source file belongs to. Dependencies may also be found other ways such as from the CommonJS `require` function.

### Directives

<!-- prettier-ignore-start -->
| **Directive**                                           | **Default value**           |
| ------------------------------------------------------- | --------------------------- |
| `# gazelle:js enabled\|disabled`                        | `enabled`                   |
| Enable the JavaScript directives. |
| `# gazelle:js_tsconfig [custom_target_name] enabled\|disabled` | `enabled`              |
| Enable generation of `ts_config` rules and reflection of tsconfig attributes into `ts_project` rules. When a custom target name is provided (e.g. `{dirname}_e2e disabled`), controls generation for that specific target group only. Without a target name, sets the default for all targets.<br />This value is inherited by sub-directories. |
| `# gazelle:js_proto enabled\|disabled\|aspect`          | `enabled`                   |
| `enabled` generates a `ts_proto_library` wrapping each `proto_library`. `aspect` (**EXPERIMENTAL**) skips `ts_proto_library` and resolves proto-generated imports (`*_pb`, `*_pb.js`, `*_pb.d.ts`) directly to the `proto_library` target — requires rules_js >= the aspect-on-proto_library change ([rules_js#a413051](https://github.com/aspect-build/rules_js/commit/a413051)) so `js_library`/`ts_project` can depend on a `proto_library` directly. `disabled` generates no proto-related target and leaves proto-generated imports unresolved. |
| `# gazelle:js_npm_package enabled\|disabled\|referenced`| `referenced`                |
| Enable generation of `npm_package` targets.<br />DEPRECATED: `referenced` will only generate `npm_package` targets for packages that are referenced by other projects. |
| `# gazelle:js_package_rule_kind js_library\|npm_package`| `npm_package`               |
| The target type to use for the npm package rule. |
| `# gazelle:js_visibility [target_name] _labels_...`     |                             |
| Set the `visibility` for generated `ts_project\|js_library` source targets. When the first token is not a label, it is treated as the target name to apply visibility to (defaults to `{dirname}`). |
| `# gazelle:js_pnpm_lockfile _lockfile_`                 | `pnpm-lock.yaml`            |
| Path to the `pnpm-lock.yaml` file containing available npm packages. <br />This value is inherited by sub-directories and applied relative to each BUILD. |
| `# gazelle:js_tsconfig_file [custom_target_name] _filename_`                 | `tsconfig.json`             |
| Path (relative to each package) for locating a `tsconfig.json` file. When a custom target name is provided (e.g. `{dirname}_tests tsconfig.test.json`), sets a per-target override so that target group uses a different tsconfig. Without a target name, sets the default for all targets. This replaces the former `js_test_tsconfig_file` directive. |
| `# gazelle:js_tsconfig_ignore [custom_target_name] _property_`              | `[]`                        |
| Specify a tsconfig related `ts_project` attribute which should not be generated. When a custom target name is provided (e.g. `{dirname}_e2e tsconfig`), the ignore applies only to that target group; otherwise it applies to all targets. Attributes include the core `tsconfig` attribute as well as all attributes that must be kept in sync with the tsconfig such as `root_dir`, `declaration`, `incremental`, `composite` etc. |
| `# gazelle:js_tsconfig_package_deps enabled\|disabled`                      | `disabled`                 |
| Add `package.json` files to the `deps` of generated `ts_config` rules so that `tsc`'s `package.json` lookups (e.g. for `"type"`, `"types"`, `"exports"`) are present in the sandbox. When enabled, a `package.json` co-located with the `tsconfig.json` is added to its `ts_config` rule's `deps`. In addition, every nested Bazel package that contains a `package.json` but no `tsconfig.json` (and is therefore covered by an ancestor's tsconfig) gets a forwarding `ts_config` rule generated whose `src` points to the ancestor's `ts_config` and whose `deps` include the local `package.json`. A package with a `tsconfig.json` but no `package.json` of its own depends on a `js_library` that the Bazel package containing the nearest ancestor `package.json` generates for it (named `package_json`); that package must also have this directive enabled. That `js_library` is only generated while a descendant `ts_config` needs it, and is removed once none does. Applies to all configured tsconfig groups (default and custom). This value is inherited by sub-directories. |
| `# gazelle:js_ignore_imports _glob_`                    |                             |
| Imports matching the glob will be ignored when generating BUILD files in the specifying directory and descendants. |
| `# gazelle:js_assets import\|jsx\|url`                  |                             |
| Specify a comma- or whitespace-separated list of asset types to collect (any of `import`, `jsx`, or `url`). If this directive is not set, all three types are collected by default. For example, `# gazelle:js_assets import` collects only import-based assets, opting out of `jsx` and `url`. |
| `# gazelle:js_resolve _glob_ _target_`                  |                             |
| Imports matching the glob will be resolved to the specified target within the specifying directory and descendants.<br />This directive is an extension of the standard `resolve` directive with added glob support and only applying to JavaScript rules. |
| `# gazelle:js_validate_import_statements error\|warn\|off`   | `error`                      |
| Ensure all import statements map to a known dependency. |
| `# gazelle:js_project_naming_convention _name_`         | `{dirname}`                 |
| The format used to generate the name of the main `ts_project` rule. |
| `# gazelle:js_tests_naming_convention _name_`           | `{dirname}_tests`           |
| The format used to generate the name of the test `ts_project` rule. |
| `# gazelle:js_proto_naming_convention _name_`           | `{proto_library}_ts`        |
| The format used to generate the name of the `ts_proto_library` rule. |
| `# gazelle:js_files [custom_target_name] _glob_`        | `**/*.{ts,tsx,mts,cts}`     |
| A glob pattern for files to be included in the main `ts_project` target, or a custom target.<br />Files of any extension can match. Files that are not JavaScript, TypeScript or JSON are added to the target's `assets`, or to its `srcs` when the target has no transpiled sources and is generated as `js_library`.<br />The package's build file is never collected, however broad the glob; list it with `# keep` to include it.<br />Multiple patterns can be specified by using the `js_files` directive multiple times.<br />When specified the inherited configuration is replaced, not extended.<br />A `js_library` has no `assets` attribute, so when a `ts_project` target (or the kind it is mapped to) becomes a `js_library`, or a rule of the kind `js_library` has `assets`, the attribute is removed and files still in the target are `srcs`. It is an error if the rule, `assets` or an entry of it is marked `# keep`, if `assets` is not a plain list, or if pinned `srcs` don't list a removed entry that is still one of the target's files in a plain list (a glob, `select()`, variable, or label naming the main repository by name doesn't count). A rule of the kind `js_library` is mapped to keeps its `assets`. |
| `# gazelle:js_test_files [custom_target_name] _glob_`   | `**/*.{spec,test}.{ts,tsx,mts,cts}` |
| Equivalent to `js_files` but for the test `ts_project` target, or a custom test target. |
| `# gazelle:js_asset_files [custom_target_name] _glob_`  |                             |
| A glob pattern for files to be included in the `assets` of the main `ts_project` target, or a custom target, in addition to the assets detected within parsed source files (see `js_assets`).<br />As with `js_files`, the package's build file is never collected.<br />Multiple patterns can be specified by using the `js_asset_files` directive multiple times.<br />When specified the inherited configuration is replaced, not extended.<br />A target with no transpiled sources is generated as `js_library`, which has no `assets` attribute, so matching files are added to its `srcs`, as with `js_files`. That is an error if the target's existing rule is marked `# keep`, has pinned `srcs` (a `# keep` on the attribute, or a non-list value such as a glob), or is of the kind `js_library` is mapped to and has `assets`. |
| `# gazelle:js_import [custom_target_name] _specifier_ [nearest]` |                       |
| **EXPERIMENTAL.** Import a specifier that no source file imports explicitly, to add dependencies to generated `js_library` and `ts_project` targets. It applies to the main library target, or to the named target group, such as `{dirname}_tests` or one declared by `js_files`.<br />The specifier follows JS import semantics, with the BUILD file declaring the directive as the importing file: a `./` or `../` path is a file relative to that package, and a bare specifier is an npm package. An absolute `/` path is an error. It is resolved like an import parsed from a source file, but only adds a dependency: unlike an import in a source file, it never makes a local file one of the target's `srcs` or `assets`.<br />With `nearest`, the `./` path is relative to each directory from the importing package up to the workspace root instead, whether or not that directory is a Bazel package, and resolves to the nearest provider, so a nearer provider shadows one further up. A `js_resolve` or `gazelle:resolve` override of a directory's path counts as a provider there, and a target providing the file itself needs no dep. A trailing `nearest` is always read as the mode word.<br />Unresolved imports are not errors, since the directive is inherited by sub-packages that may have no provider.<br />When specified the inherited configuration is extended, not replaced. Use `js_ignore_imports` with the specifier as written to drop an inherited import; it also drops source imports written the same way. |
| `# gazelle:js_npm_package_target_name _name_`           | `{dirname}`                 |
| The format used to generate the name of the `npm_package` target.<br />The package target depends on the default source group, plus anything it explicitly depends on such as via `package.json` fields (`main`, `exports`, `types`, `typings`) pointing to outputs of other targets.<br />Files published via the `package.json` `files` field are also included: matching files are added to the package `srcs`, and `files` entries owned by other targets (generated files, subdirectory targets) are added as dependencies. |
<!-- prettier-ignore-end -->

## Build setup

> **The setup below is only required when building the Gazelle binary from source.** Users of [`aspect_gazelle_prebuilt`](../../prebuilt/) can skip it entirely — that module ships a prebuilt Gazelle binary, so you don't depend on `aspect_gazelle_js` (or any other `aspect_gazelle_*` module), compile the Rust parser, or need a Go, Rust, or LLVM toolchain at all.

The JS/TS import parser is implemented in Rust (using [oxc](https://oxc.rs/)) and linked into the Gazelle binary via cgo. Building this module therefore compiles a Rust static library through [rules_rs](https://github.com/hermeticbuild/rules_rs) and a hermetic LLVM C/C++ toolchain.

`@aspect_gazelle_js` **registers** the Rust and LLVM toolchains itself, so consumers do not register them. But two things cannot propagate through the module graph and must be set by every module that builds this parser — directly, or transitively via a `gazelle_binary` that embeds it.

First, declare `@llvm` so the `@llvm//config:...` flag below resolves (bzlmod only exposes a repo by apparent name to modules that declare it). In `MODULE.bazel`:

```starlark
bazel_dep(name = "llvm", version = "0.8.3")  # match the version @aspect_gazelle_js pins
```

Then add the following to your `.bazelrc`:

```
# Use the hermetic LLVM C/C++ toolchain (provided by @aspect_gazelle_js) to
# build the Rust parser and link it via cgo.
common --repo_env=BAZEL_DO_NOT_DETECT_CPP_TOOLCHAIN=1
common --repo_env=BAZEL_NO_APPLE_CPP_TOOLCHAIN=1
common --linkopt=-no-pie

# Stub libgcc_s; rules_rust tool binaries otherwise link against a non-hermetic
# system libgcc_s that the LLVM sysroot lacks ("unable to find library -lgcc_s").
common --@llvm//config:experimental_stub_libgcc_s=True
```

Notes:

- `--linkopt=-no-pie` works around a Go stdlib + lld PIE-link incompatibility for cgo binaries. It can be dropped once Go reliably links cgo binaries as PIE (expected in Go 1.27 — see [golang/go#77601](https://github.com/golang/go/pull/77601) and [golang/go#76858](https://github.com/golang/go/pull/76858)).
- Within this repository these flags live in [`tools/rust.bazelrc`](../../tools/rust.bazelrc), imported by each workspace that builds the parser (`language/js`, `runner`, `runner/e2e/bin`).
