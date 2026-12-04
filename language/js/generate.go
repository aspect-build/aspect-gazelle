/*
 * Copyright 2023 Aspect Build Systems, Inc.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package gazelle

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"iter"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	common "github.com/aspect-build/aspect-gazelle/common"
	"github.com/aspect-build/aspect-gazelle/common/cache"
	BazelLog "github.com/aspect-build/aspect-gazelle/common/logger"
	ruleUtils "github.com/aspect-build/aspect-gazelle/common/rule"
	node "github.com/aspect-build/aspect-gazelle/language/js/node"
	parser "github.com/aspect-build/aspect-gazelle/language/js/parser"
	pnpm "github.com/aspect-build/aspect-gazelle/language/js/pnpm"
	proto "github.com/aspect-build/aspect-gazelle/language/js/proto"
	"github.com/aspect-build/aspect-gazelle/language/js/typescript"
	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/label"
	"github.com/bazelbuild/bazel-gazelle/language"
	"github.com/bazelbuild/bazel-gazelle/resolve"
	"github.com/bazelbuild/bazel-gazelle/rule"
	"github.com/bazelbuild/bazel-gazelle/walk"
	bzl "github.com/bazelbuild/buildtools/build"
	"github.com/emirpasic/gods/v2/sets/treeset"
)

const (
	// The filename (with any of the TS extensions) imported when importing a directory.
	IndexFileName      = "index"
	SlashIndexFileName = "/" + IndexFileName

	NpmPackageFilename = "package.json"

	DefaultRootTargetName = "root"

	configRelExtension = "__aspect_js_rel"
)

var tsProjectReflectedConfigAttributes = []string{
	"tsconfig",
	"allow_js",
	"composite",
	"declaration",
	"declaration_dir",
	"declaration_map",
	"emit_declaration_only",
	"source_map",
	"incremental",
	"ts_build_info_file",
	"no_emit",
	"resolve_json_module",
	"preserve_jsx",
	"out_dir",
	"root_dir",
}

func (ts *typeScriptLang) getImportLabel(imp string) *label.Label {
	return ts.fileLabels[imp]
}

// GenerateRules extracts build metadata from source files in a directory.
// GenerateRules is called in each directory where an update is requested
// in depth-first post-order.
func (ts *typeScriptLang) GenerateRules(args language.GenerateArgs) language.GenerateResult {
	// TODO: move to common location or fix/patch a feature in gazelle
	args.Config.Exts[configRelExtension] = args.Rel

	cfg := args.Config.Exts[LanguageName].(*JsGazelleConfig)

	// Collect any labels that could be imported
	ts.collectFileLabels(args)

	// When we return empty, we mean that we don't generate anything, but this
	// still triggers the indexing for all the TypeScript targets in this package.
	if !cfg.GenerationEnabled() {
		BazelLog.Tracef("GenerateRules(%s) disabled: %s", LanguageName, args.Rel)
		return language.GenerateResult{}
	}

	BazelLog.Tracef("GenerateRules(%s): %s", LanguageName, args.Rel)

	var result language.GenerateResult

	ts.addPackageRules(cfg, args, &result)
	ts.addSourceRules(cfg, args, &result)
	ts.addTsConfigRules(cfg, args, &result)

	if cfg.ProtoTsTargetGenerationEnabled() {
		ts.addTsProtoRules(cfg, args, &result)
	}

	return result
}

func (ts *typeScriptLang) tsPackageInfoToRelsToIndex(cfg *JsGazelleConfig, args language.GenerateArgs, info *TsProjectInfo) []string {
	i := []string{}

	// Workspace references of the pnpm project (if any) this package belongs to.
	if project := ts.pnpmProjects.GetProject(cfg.rel); project != nil {
		for _, pkg := range project.GetLocalReferences() {
			i = append(i, pkg)
		}
	}

	// The node package scope (nearest package.json) used to expand subpath
	// imports and self-references below.
	packageScope, hasPackageScope := ts.packageScopeDir(cfg.rel)

	for it := info.imports.Iterator(); it.Next(); {
		impt := it.Value()

		// A nearest import is a path relative to each directory its walk tries.
		if impt.Nearest {
			for rel := range ancestorRels(cfg.rel) {
				i = append(i, joinPkg(rel, impt.Imp))
			}
			continue
		}

		// Might be a direct import of a file or dir
		i = append(i, impt.Imp)

		// Might require tsconfig path expansion (rootDir[s], paths etc.), as resolveImport expands it
		for _, p := range ts.tsconfig.ExpandPaths(impt.SourcePath, impt.ImportPath, info.groupName) {
			i = append(i, toExpandedImportSpecPath(p))
		}

		// Might be a node-style '#' subpath import mapped to package files via
		// package.json 'imports', or a self-reference (the package's own name)
		// mapped to package files via 'exports'. Both must declare their target
		// directories so lazy indexing reaches them.
		if hasPackageScope {
			if packageJson, _ := ts.getPackageJson(args.Config, packageScope); packageJson != nil {
				if node.IsSubpathImport(impt.Imp) {
					// './'-relative 'imports' targets are package files; external
					// package targets are resolved via pnpm.
					for _, target := range packageJson.ResolveImport(impt.Imp) {
						if strings.HasPrefix(target, "./") {
							i = append(i, path.Join(packageScope, target))
						}
					}
				} else if impPkg, impSubpath := node.ParseImportPath(impt.Imp); impPkg != "" && impPkg == packageJson.Name {
					// Self-reference 'exports' targets are always package files.
					for _, target := range packageJson.ResolveExport(impSubpath) {
						i = append(i, path.Join(packageScope, target))
					}
				}
			}
		}
	}

	return i
}

// groupTsconfig pairs a per-target tsconfig with the workspace-relative directory it was registered.
type groupTsconfig struct {
	rel    string
	config *typescript.TsConfig
}

// newTargetGlobClassifier returns a function that maps each file to the target
// group whose globs (selected by globsOf) match the file.
func newTargetGlobClassifier(cfg *JsGazelleConfig, groupTsconfigs map[string]groupTsconfig, globsOf func(*TargetGroup) []string) func(filePath string) *TargetGroup {
	targets := cfg.GetSourceTargets()
	type entry struct {
		target *TargetGroup
		glob   common.GlobExpr
	}
	entries := make([]entry, 0, len(targets))
	for i := len(targets) - 1; i >= 0; i-- {
		target := targets[i]
		sources := globsOf(target)
		if len(sources) == 0 {
			continue
		}
		rootDir := "."
		if tc := groupTsconfigs[target.name].config; tc != nil {
			rootDir = tsconfigRootDirRelative(tc.ConfigDir, tc.RootDir, cfg.rel)
		}
		for _, expr := range sources {
			if strings.Contains(expr, rootDirVar) {
				expr = path.Clean(strings.Replace(expr, rootDirVar, rootDir, 1))
			}
			glob, _ := common.ParseGlobExpression(expr)
			entries = append(entries, entry{target: target, glob: glob})
		}
	}

	// No globs configured, quick exit to no target.
	if len(entries) == 0 {
		return func(string) *TargetGroup { return nil }
	}

	return func(filePath string) *TargetGroup {
		for _, e := range entries {
			if e.glob(filePath) {
				return e.target
			}
		}
		return nil
	}
}

func (ts *typeScriptLang) addSourceRules(cfg *JsGazelleConfig, args language.GenerateArgs, result *language.GenerateResult) {
	targets := cfg.GetSourceTargets()

	// Resolve the tsconfig for each target for quick-access in per-file loops below.
	groupTsconfigs := make(map[string]groupTsconfig, len(targets))
	for _, group := range targets {
		anchorRel, configRel, c := ts.tsconfig.FindConfig(args.Rel, group.name)
		rel := anchorRel
		if !cfg.GetTsConfigPackageDepsEnabled() {
			rel = configRel
		}
		groupTsconfigs[group.name] = groupTsconfig{rel: rel, config: c}
	}

	// Build classifiers to efficiently determine a file's target group.
	classifyFile := newTargetGlobClassifier(cfg, groupTsconfigs, (*TargetGroup).sourceGlobs)
	classifyAsset := newTargetGlobClassifier(cfg, groupTsconfigs, (*TargetGroup).assetGlobs)

	// Set of source and generated source files per target.
	sourceFileGroups := make(map[string]map[string]struct{}, len(cfg.GetSourceTargets()))
	generatedFileGroups := make(map[string]map[string]struct{}, len(cfg.GetSourceTargets()))

	// Set of asset files per target collected via custom asset globs.
	assetFileGroups := make(map[string]map[string]struct{})

	// Collect data files which *may* be added to a target if imported within the sources.
	dataFiles := make([]string, 0, 5)

	// Util for adding a file to a source group, an asset group or the data files.
	// Build files describe the package to Bazel rather than being part of its content,
	// so no source or asset glob collects them, however broad.
	processPotentialSourceFile := func(groups map[string]map[string]struct{}, file string) {
		if !args.Config.IsValidBuildFileName(file) {
			if target := classifyFile(file); target != nil {
				if BazelLog.IsTraceEnabled() {
					BazelLog.Tracef("add '%s' src '%s/%s'", target.name, args.Rel, file)
				}

				g, hasGroup := groups[target.name]
				if !hasGroup {
					g = make(map[string]struct{}, 10)
					groups[target.name] = g
				}
				g[file] = struct{}{}
				return
			}

			// Files not collected as a source may be collected as an asset
			// of a target group via custom asset globs.
			if target := classifyAsset(file); target != nil {
				if BazelLog.IsTraceEnabled() {
					BazelLog.Tracef("add '%s' asset '%s/%s'", target.name, args.Rel, file)
				}

				g, hasGroup := assetFileGroups[target.name]
				if !hasGroup {
					g = make(map[string]struct{}, 10)
					assetFileGroups[target.name] = g
				}
				g[file] = struct{}{}
				return
			}
		}

		// Not collected by any target group, but may still be considered "data"
		// of other source-importing targets such as npm package targets.
		if BazelLog.IsTraceEnabled() {
			BazelLog.Tracef("add data file '%s/%s'", args.Rel, file)
		}
		dataFiles = append(dataFiles, file)
	}

	// Collect source files.
	for _, file := range args.RegularFiles {
		processPotentialSourceFile(sourceFileGroups, file)
	}

	// Collect generated files.
	for _, file := range args.GenFiles {
		processPotentialSourceFile(generatedFileGroups, file)
	}

	// Determine if this is a pnpm project and if a package target should be generated.
	isPnpmPackage := ts.pnpmProjects.IsProject(args.Rel)
	hasPackageTarget := isPnpmPackage && (cfg.GetNpmPackageGenerationMode() == NpmPackageEnabledMode || cfg.GetNpmPackageGenerationMode() == NpmPackageReferencedMode && ts.pnpmProjects.IsReferenced(args.Rel))

	// The package/directory name variable value used to render the target names.
	packageName := toDefaultTargetName(args, DefaultRootTargetName)

	// Set of walkable package files for O(1) membership checks when filtering
	// pinned/kept srcs down to entries that parseFiles can actually read.
	walkableFiles := make(map[string]struct{}, len(args.RegularFiles))
	for _, f := range args.RegularFiles {
		walkableFiles[f] = struct{}{}
	}

	// Create rules for each target group.
	sourceRules := make(map[string]*rule.Rule, len(sourceFileGroups))
	for _, group := range cfg.GetSourceTargets() {
		// The project rule name. Can be configured to map to a different name.
		ruleName := cfg.RenderSourceTargetName(group.name, packageName, hasPackageTarget)

		var ruleSrcs, ruleGenSrcs []string

		existing := ruleUtils.GetFileRuleByName(args, ruleName)
		existingIsManaged := existing != nil && sourceRuleKinds.Contains(existing.Kind())
		pinned := existingIsManaged && srcsArePinned(existing)

		// If the existing rule's srcs are pinned, parse and use that list as-is.
		if pinned {
			customSrcs, err := ruleUtils.ExpandSrcs(args.RegularFiles, existing.Attr("srcs"))
			if err != nil {
				BazelLog.Infof("Failed to expand custom srcs %s:%s - %v", args.Rel, existing.Name(), err)
			}

			for _, s := range customSrcs {
				if _, ok := walkableFiles[s]; ok {
					ruleSrcs = append(ruleSrcs, s)
				}
			}
		} else {
			srcSet := sourceFileGroups[group.name]
			genSet := generatedFileGroups[group.name]

			// Include any `# keep`'d entries from a list-form srcs so their imports
			// and `declare module` statements are still parsed/indexed (issue #156).
			if existingIsManaged {
				for kept := range keptSrcs(existing.Attr("srcs")) {
					if _, ok := srcSet[kept]; ok {
						continue
					}
					if _, ok := genSet[kept]; ok {
						continue
					}
					// Skip non-walkable entries (Bazel labels, genrule outputs).
					if _, ok := walkableFiles[kept]; !ok {
						continue
					}
					if srcSet == nil {
						srcSet = make(map[string]struct{}, 1)
					}
					srcSet[kept] = struct{}{}
				}
			}

			ruleSrcs = setToSlice(srcSet)
			ruleGenSrcs = setToSlice(genSet)
		}

		if len(ruleSrcs) == 0 {
			// No walkable sources; remove the rule unless it is pinned.
			if !pinned {
				ruleUtils.RemoveRule(args, ruleName, sourceRuleKinds, result)
			}
		} else {
			gt := groupTsconfigs[group.name]
			// Add or edit/merge a rule for this source group.
			srcRule, srcGenErr := ts.addProjectRule(
				cfg,
				gt.rel,
				gt.config,
				args,
				group,
				ruleName,
				ruleSrcs,
				ruleGenSrcs,
				setToSlice(assetFileGroups[group.name]),
				dataFiles,
				result,
			)
			if srcGenErr != nil {
				common.GenerationErrorf(args.Config, "Source rule generation error: %v", srcGenErr)
				return
			}

			sourceRules[group.name] = srcRule
		}
	}

	// If this is a package wrap the main ts_project() rule with npm_package()
	if hasPackageTarget {
		// Only the default source group is auto-wired as a dep of the package target;
		// custom groups must be pulled in via a package.json entry (main/exports/types/typings).
		var srcLabel *label.Label
		if srcRule, hasDefaultLib := sourceRules[DefaultLibraryName]; hasDefaultLib {
			srcLabel = &label.Label{
				Name:     srcRule.Name(),
				Repo:     args.Config.RepoName,
				Pkg:      args.Rel,
				Relative: true,
			}
		}

		ts.addPackageRule(cfg, args, packageName, dataFiles, srcLabel, result)
	}
}

func (ts *typeScriptLang) addPackageRule(cfg *JsGazelleConfig, args language.GenerateArgs, packageName string, dataFiles []string, srcLabel *label.Label, result *language.GenerateResult) {
	npmPackageInfo := newTsPackageInfo(srcLabel)

	packageJsonPath := path.Join(args.Rel, NpmPackageFilename)

	// The package.json may not exist if it is generated or for some reason does not exist on disk.
	var packageJsonEntries []string
	var packageJsonFiles []string
	if packageJson, err := ts.getPackageJson(args.Config, args.Rel); err != nil {
		common.MisconfiguredErrorf(args.Config, "Failed to parse %q: %v", packageJsonPath, err)
		return
	} else if packageJson != nil {
		packageJsonEntries = packageJson.Entries
		packageJsonFiles = packageJson.Files
	} else if slices.Contains(args.GenFiles, NpmPackageFilename) {
		BazelLog.Debugf("Generated package.json for %q", args.Rel)
	} else {
		// A pnpm project with no walkable package.json: either deleted but still
		// referenced by the lockfile, or excluded from the walk. Entries such as
		// main/exports/types are not parsed in this case.
		BazelLog.Warnf("No package.json found for pnpm project %q", args.Rel)
	}

	for _, impt := range packageJsonEntries {
		if cfg.IsImportIgnored(impt) {
			continue
		}

		if slices.Contains(dataFiles, impt) {
			npmPackageInfo.sources.Add(impt)
		} else {
			if strings.Contains(impt, "*") {
				BazelLog.Debugf("Wildcard import %q in %q not supported", impt, packageJsonPath)
				continue
			}

			npmPackageInfo.addFileImport(args.Rel, impt)
		}
	}

	ts.addPackageJsonFiles(cfg, args, packageJsonPath, packageJsonFiles, dataFiles, npmPackageInfo)

	// An npm package is not publishable without its package.json, so the package target must always
	// carry it. Add it as a source when this rule owns the file, otherwise depend on whichever rule
	// does own it, such as one declared by a 'js_files' directive. A testonly owner (a test group)
	// fails Bazel analysis, since the package target is not testonly.
	if slices.Contains(dataFiles, NpmPackageFilename) {
		npmPackageInfo.sources.Add(NpmPackageFilename)
	} else {
		npmPackageInfo.addFileImport(args.Rel, NpmPackageFilename)
	}

	packageTargetName := cfg.RenderNpmPackageTargetName(packageName)
	packageTargetKind := NpmPackageKind
	if cfg.packageTargetKind == PackageTargetKind_Library {
		packageTargetKind = JsLibraryKind
	}

	npmPackageVisibility := fmt.Sprintf("//%s:__pkg__", cfg.PnpmLockDir())

	npmPackage := rule.NewRule(packageTargetKind, packageTargetName)
	npmPackage.SetPrivateAttr("ts_project_info", &npmPackageInfo.TsProjectInfo)
	npmPackage.SetAttr("srcs", npmPackageInfo.sources.Values())
	npmPackage.SetAttr("visibility", []string{npmPackageVisibility})

	result.Gen = append(result.Gen, npmPackage)
	result.Imports = append(result.Imports, npmPackageInfo)
	result.RelsToIndex = append(result.RelsToIndex, ts.tsPackageInfoToRelsToIndex(cfg, args, &npmPackageInfo.TsProjectInfo)...)

	BazelLog.Infof("add rule '%s' '%s:%s'", cfg.packageTargetKind, args.Rel, packageTargetName)
}

// addFileImport declares an import on file, relative to the package directory rel, for a file the
// package target references through its package.json but which is not a local data file: an
// entry such as 'main' or 'exports', a 'files' entry, or the package.json itself. The import is
// resolved to whichever rule owns the file. It is optional because package.json references are
// experimental, and a referenced file may not exist anywhere, in which case npm does not publish it.
func (p *TsPackageInfo) addFileImport(rel, file string) {
	p.imports.Add(ImportStatement{
		ImportSpec: resolve.ImportSpec{
			Lang: LanguageName,
			Imp:  path.Join(rel, file),
		},
		ImportPath: file,
		SourcePath: path.Join(rel, NpmPackageFilename),
		Optional:   true,
	})
}

// addPackageJsonFiles ensures files published via the package.json 'files'
// patterns are included in the package target. Matching data files are added
// as sources; exact paths that are not local data files (generated files,
// files owned by targets in subdirectories) and matching generated files are
// resolved the same way as package.json entries such as 'main' and 'exports'.
func (ts *typeScriptLang) addPackageJsonFiles(cfg *JsGazelleConfig, args language.GenerateArgs, packageJsonPath string, patterns, dataFiles []string, npmPackageInfo *TsPackageInfo) {
	if len(patterns) == 0 {
		return
	}

	// Patterns are treated as a set (match an include and no exclude), not npm's
	// sequential order where a later pattern re-includes an "!" exclusion.
	var includes, excludes []string
	for _, pattern := range patterns {
		negated := strings.HasPrefix(pattern, "!")
		pattern = strings.TrimPrefix(pattern, "!")

		if cfg.IsImportIgnored(pattern) {
			continue
		}

		// A pattern naming a directory also includes everything within it.
		if negated {
			excludes = append(excludes, pattern, pattern+"/**")
			continue
		}

		// A known local data file is a file, not a directory, so skip the
		// directory-contents expansion that would otherwise never match.
		isDataFile := slices.Contains(dataFiles, pattern)
		if !isDataFile {
			includes = append(includes, pattern+"/**")
		}

		// An exact path that is not a local data file may still exist elsewhere
		// such as a generated file or a file owned by a subdirectory target.
		if !strings.ContainsAny(pattern, "*?[{") && !isDataFile {
			npmPackageInfo.addFileImport(args.Rel, pattern)
		} else {
			includes = append(includes, pattern)
		}
	}

	if len(includes) == 0 {
		return
	}

	filesMatch, err := common.ParseGlobExpressionsWithExcludes(includes, excludes)
	if err != nil {
		BazelLog.Warnf("Invalid %q files patterns: %v", packageJsonPath, err)
		return
	}

	for _, file := range dataFiles {
		if filesMatch(file) && !cfg.IsImportIgnored(file) {
			npmPackageInfo.sources.Add(file)
		}
	}

	// Generated files resolve to the generating target's output.
	for _, file := range args.GenFiles {
		if filesMatch(file) && !cfg.IsImportIgnored(file) {
			npmPackageInfo.addFileImport(args.Rel, file)
		}
	}
}

// getPackageJson lazily parses and returns the package.json data of the given
// directory. Returns nil if the directory does not contain a package.json,
// an error if the package.json fails to parse. Like the Node.js runtime, a
// package.json is only parsed (and only fails) when actually consulted.
func (ts *typeScriptLang) getPackageJson(c *config.Config, rel string) (*node.PackageJson, error) {
	if _, found := ts.packageJsonDirs[rel]; !found {
		return nil, nil
	}

	// Memoize the parse: getPackageJson is consulted per-import during
	// resolution, and the parser cache is the noop cache by default.
	if pkg, found := ts.packageJsons[rel]; found {
		return pkg, nil
	}

	packageJsonPath := path.Join(rel, NpmPackageFilename)

	packageJson, _, err := cache.Get(c).LoadOrStoreFile(c.RepoRoot, packageJsonPath, "node.ParsePackageJson", func(path string, content []byte) (any, error) {
		return node.ParsePackageJson(bytes.NewReader(content))
	})
	if err != nil {
		return nil, err
	}

	pkg := packageJson.(node.PackageJson)
	ts.packageJsons[rel] = &pkg
	return &pkg, nil
}

// packageScopeDir returns the directory of the nearest package.json at or above
// rel — the node "package scope" used to resolve 'imports' and self-'exports'.
// Unlike a pnpm project this honors any package.json, including nested and
// non-workspace ones, matching the node module resolution algorithm.
func (ts *typeScriptLang) packageScopeDir(rel string) (string, bool) {
	for dir := range ancestorRels(rel) {
		if _, found := ts.packageJsonDirs[dir]; found {
			return dir, true
		}
	}

	return "", false
}

// collectTsConfigPackageJsonDeps returns label deps for every package.json file
// in this Bazel package, and whether one sits at args.Rel itself, which is the
// one tsc finds for args.Rel's own files (tsc stops at the first package.json
// walking up).
func (ts *typeScriptLang) collectTsConfigPackageJsonDeps(args language.GenerateArgs) (deps []*label.Label, hasBaseLocal bool) {
	for _, f := range args.RegularFiles {
		if path.Base(f) == NpmPackageFilename {
			l := label.New(args.Config.RepoName, args.Rel, f)
			deps = append(deps, &l)
			hasBaseLocal = hasBaseLocal || f == NpmPackageFilename
		}
	}
	return deps, hasBaseLocal
}

// relDir is path.Dir with "" rather than "." for a file at the top.
func relDir(p string) string {
	if d := path.Dir(p); d != "." {
		return d
	}
	return ""
}

// packageJsonTargetName names the js_library for the package.json in
// dir, relative to its Bazel package ("" for the package's own directory).
func packageJsonTargetName(dir string) string {
	if dir == "" {
		return "package_json"
	}
	return strings.ReplaceAll(dir, "/", "_") + "_package_json"
}

// addPackageJsonLibraries emits a js_library for each package.json in this
// Bazel package that a descendant Bazel package needs, and removes ones that
// are no longer needed. A ts_config may only copy source files of its own
// package into the output tree; a descendant depends on this library, whose
// file is already there, instead.
func (ts *typeScriptLang) addPackageJsonLibraries(cfg *JsGazelleConfig, args language.GenerateArgs, result *language.GenerateResult) {
	// Without the directive a rule of this shape is hand-written, not stale,
	// and must survive.
	if !cfg.GetTsConfigPackageDepsEnabled() {
		return
	}

	emitted := make(map[string]struct{})
	for _, f := range args.RegularFiles {
		if path.Base(f) != NpmPackageFilename {
			continue
		}
		dir := relDir(f)
		scopeRel := path.Join(args.Rel, dir)
		name := packageJsonTargetName(dir)
		l := label.New(args.Config.RepoName, args.Rel, name)
		if req := ts.usedPackageJsonDirs[scopeRel]; req != nil {
			req.satisfied = true
		} else if !ts.unregeneratedDescendantUses(scopeRel, l) {
			continue
		}
		r := rule.NewRule(JsLibraryKind, name)
		r.SetAttr("srcs", []string{f})
		r.SetAttr("visibility", []string{":__subpackages__"})
		result.Gen = append(result.Gen, r)
		result.Imports = append(result.Imports, nil)
		emitted[name] = struct{}{}
	}

	if args.File != nil {
		for _, r := range args.File.Rules {
			if _, ok := emitted[r.Name()]; !ok && isPackageJsonLibrary(args.Config, r) {
				result.Empty = append(result.Empty, rule.NewRule(JsLibraryKind, r.Name()))
			}
		}
	}
}

// isKind reports whether r is of kind, or of the kind map_kind renames it to.
// Gazelle hands Imports and Resolve a copy of a rule with its original kind,
// but other rules of a BUILD file carry their mapped kinds.
func isKind(c *config.Config, r *rule.Rule, kind string) bool {
	return r.Kind() == kind || (c.KindMap[kind].KindName != "" && r.Kind() == c.KindMap[kind].KindName)
}

// packageJsonLibrarySrc returns the package.json r carries if r is a
// js_library whose only src is a package.json.
func packageJsonLibrarySrc(c *config.Config, r *rule.Rule) (string, bool) {
	if !isKind(c, r, JsLibraryKind) {
		return "", false
	}
	srcs := r.AttrStrings("srcs")
	if len(srcs) != 1 || path.Base(srcs[0]) != NpmPackageFilename {
		return "", false
	}
	return srcs[0], true
}

// isPackageJsonLibrary reports whether r has the shape of a js_library
// generated by addPackageJsonLibraries.
func isPackageJsonLibrary(c *config.Config, r *rule.Rule) bool {
	src, ok := packageJsonLibrarySrc(c, r)
	return ok && r.Name() == packageJsonTargetName(relDir(src))
}

// unregeneratedDescendantUses reports whether a BUILD file below rel that this
// run does not regenerate already lists l in a deps attribute, as when gazelle
// runs on an ancestor only. Descendants this run regenerates record their need
// in usedPackageJsonDirs instead. Directories with their own package.json are
// skipped: tsc resolves everything below them to that file. So is
// node_modules, which holds no BUILD files of the workspace's own but may be
// large and is not always excluded from gazelle's walk.
//
// The walk cannot stop at regenerated directories: a non-recursive run may
// regenerate a directory but not its subdirectories. Directories the run
// visited are cached, so the walk only costs I/O for the ones it did not.
func (ts *typeScriptLang) unregeneratedDescendantUses(rel string, l label.Label) bool {
	d, err := walk.GetDirInfo(rel)
	if err != nil {
		return false
	}
	for _, sub := range d.Subdirs {
		if sub == "node_modules" {
			continue
		}
		subRel := path.Join(rel, sub)
		sd, err := walk.GetDirInfo(subRel)
		if err != nil || slices.Contains(sd.RegularFiles, NpmPackageFilename) {
			continue
		}
		if _, regenerated := ts.tsConfigRegeneratedRels[subRel]; !regenerated && sd.File != nil && fileDependsOn(sd.File, l) {
			return true
		}
		if ts.unregeneratedDescendantUses(subRel, l) {
			return true
		}
	}
	return false
}

// fileDependsOn reports whether any rule in f lists l in its deps.
func fileDependsOn(f *rule.File, l label.Label) bool {
	for _, r := range f.Rules {
		for _, dep := range r.AttrStrings("deps") {
			if !strings.HasSuffix(dep, l.Name) {
				continue
			}
			d, err := label.Parse(dep)
			if err != nil {
				continue
			}
			d = d.Abs("", f.Pkg)
			if d.Pkg == l.Pkg && d.Name == l.Name && (d.Repo == "" || d.Repo == l.Repo) {
				return true
			}
		}
	}
	return false
}

// packageScopeLabel returns the js_library that carries scopeRel's
// package.json in the Bazel package that contains scopeRel, or an error
// saying why that package has no such rule.
func (ts *typeScriptLang) packageScopeLabel(cfg *JsGazelleConfig, args language.GenerateArgs, scopeRel string) (label.Label, error) {
	// Gazelle configures only Bazel packages: under generation_mode update_only
	// a directory without a BUILD file belongs to the nearest configured
	// ancestor. The root config has rel "", so this always finds one.
	pkgCfg := cfg
	for !isRelAtOrAbove(pkgCfg.rel, scopeRel) {
		pkgCfg = pkgCfg.parent
	}
	pkgRel := pkgCfg.rel
	dir := strings.TrimPrefix(strings.TrimPrefix(scopeRel, pkgRel), "/")
	src := path.Join(dir, NpmPackageFilename)
	var reason string
	switch {
	case !pkgCfg.GenerationEnabled():
		reason = "js generation is disabled there"
	case !pkgCfg.GetTsConfigPackageDepsEnabled():
		reason = fmt.Sprintf("enable '# gazelle:%s' there", Directive_TsConfigPackageDeps)
	}
	if reason != "" {
		// Gazelle manages no library there, but a hand-written one serves
		// just as well.
		if r := findRule(pkgRel, func(r *rule.Rule) bool {
			s, ok := packageJsonLibrarySrc(args.Config, r)
			return ok && s == src
		}); r != nil {
			return label.New(args.Config.RepoName, pkgRel, r.Name()), nil
		}
		return label.NoLabel, fmt.Errorf("//%s does not provide it; %s", pkgRel, reason)
	}
	l := label.New(args.Config.RepoName, pkgRel, packageJsonTargetName(dir))
	req := ts.usedPackageJsonDirs[scopeRel]
	if req == nil {
		// The walk cache is gone by DoneGeneratingRules, so check now whether
		// the owning BUILD file already has the target. A rule that merely
		// shares its name, with another kind or srcs, does not count.
		exists := findRule(pkgRel, func(r *rule.Rule) bool {
			s, ok := packageJsonLibrarySrc(args.Config, r)
			return ok && s == src && r.Name() == l.Name
		}) != nil
		req = &packageJsonRequest{label: l, satisfied: exists}
		ts.usedPackageJsonDirs[scopeRel] = req
	}
	req.requesters = append(req.requesters, args.Rel)
	return l, nil
}

// packageJsonRequest records which Bazel packages depend on the js_library
// carrying a package.json in an ancestor Bazel package.
type packageJsonRequest struct {
	label      label.Label
	satisfied  bool // the owning BUILD file had the target, or this run generated it
	requesters []string
}

// findRule returns the first rule in rel's BUILD file that matches pred.
func findRule(rel string, pred func(*rule.Rule) bool) *rule.Rule {
	d, err := walk.GetDirInfo(rel)
	if err != nil || d.File == nil {
		return nil
	}
	if i := slices.IndexFunc(d.File.Rules, pred); i >= 0 {
		return d.File.Rules[i]
	}
	return nil
}

// DoneGeneratingRules warns about package.json js_library targets that
// descendants depend on but that neither this run generated nor the owning
// BUILD file already has. That happens when gazelle runs on a descendant but
// not on its ancestor, such as 'gazelle app/sub/deep'.
func (ts *typeScriptLang) DoneGeneratingRules() {
	for _, scopeRel := range slices.Sorted(maps.Keys(ts.usedPackageJsonDirs)) {
		req := ts.usedPackageJsonDirs[scopeRel]
		if req.satisfied {
			continue
		}
		requesters := make([]string, len(req.requesters))
		for i, rel := range req.requesters {
			requesters[i] = "//" + rel
		}
		BazelLog.Warnf("%s is missing (needed by %s); run gazelle on //%s to create it",
			req.label.String(), strings.Join(requesters, ", "), req.label.Pkg)
	}
}

// tsPackageJsonDir returns the directory of the nearest package.json strictly
// above rel, the one tsc consults for rel's files. Unlike packageScopeDir it
// sees package.json files in directories swept into an ancestor Bazel package.
func tsPackageJsonDir(rel string) (string, bool) {
	for rel != "" {
		rel = relDir(rel)
		// Unlike common.WalkHasPath, treat a directory gazelle cannot load
		// (e.g. a broken BUILD file) as having none rather than exiting.
		if d, err := walk.GetDirInfo(rel); err == nil && slices.Contains(d.RegularFiles, NpmPackageFilename) {
			return rel, true
		}
	}
	return "", false
}

// isRelAtOrAbove reports whether the repo-relative directory dir is rel or one
// of its ancestors.
func isRelAtOrAbove(dir, rel string) bool {
	return dir == "" || dir == rel || strings.HasPrefix(rel, dir+"/")
}

func (ts *typeScriptLang) addTsConfigRules(cfg *JsGazelleConfig, args language.GenerateArgs, result *language.GenerateResult) {
	ts.tsConfigRegeneratedRels[args.Rel] = struct{}{}
	ts.addPackageJsonLibraries(cfg, args, result)

	var packageJsonDeps []*label.Label
	var hasBaseLocal bool
	if cfg.GetTsConfigPackageDepsEnabled() {
		packageJsonDeps, hasBaseLocal = ts.collectTsConfigPackageJsonDeps(args)
	}
	hasLocalPackageJson := len(packageJsonDeps) > 0

	var emittedInfos []*TsProjectInfo
	emittedNames := make(map[string]struct{})
	for _, groupName := range cfg.TsConfigGroupNames() {
		if !cfg.GetTsConfigGenerationEnabled(groupName) {
			continue
		}

		// Probe the local config first; only walk ancestors when we need to
		// emit a forwarding rule (no local tsconfig file but a local package.json).
		tsconfig := ts.tsconfig.GetTsConfigFile(args.Rel, groupName)
		hasLocalTsconfigFile := tsconfig != nil
		if !hasLocalTsconfigFile && !hasLocalPackageJson {
			continue
		}
		if !hasLocalTsconfigFile {
			_, _, tsconfig = ts.tsconfig.FindConfig(args.Rel, groupName)
			if tsconfig == nil {
				continue
			}
		}

		tsconfigName := cfg.RenderTsConfigName(tsconfig.ConfigName)
		// Multiple groups can resolve to the same tsconfig file; emit once.
		if _, emitted := emittedNames[tsconfigName]; emitted {
			continue
		}
		emittedNames[tsconfigName] = struct{}{}

		tsconfigRule := rule.NewRule(TsConfigKind, tsconfigName)
		tsconfigRule.SetAttr("visibility", []string{":__subpackages__"})

		info := newTsProjectInfo(groupName)
		info.staticDeps = append(info.staticDeps, packageJsonDeps...)

		if hasLocalTsconfigFile {
			for _, impt := range ts.collectTsConfigImports(cfg, args, tsconfig) {
				info.AddImport(impt)
			}
			src := path.Join(tsconfig.ConfigDir, tsconfig.ConfigName)
			if args.Rel != "" {
				src = strings.TrimPrefix(src, args.Rel+"/")
			}
			tsconfigRule.SetAttr("src", src)
		} else {
			// Forward to the closest ancestor ts_config (forwarding or real) so
			// the nearest package.json is in scope per group.
			parentAnchorRel, _, _ := ts.tsconfig.FindConfig(path.Dir(args.Rel), groupName)
			parentLabel := label.New("", parentAnchorRel, tsconfigName).Rel("", args.Rel)
			tsconfigRule.SetAttr("src", parentLabel.BzlExpr())
		}

		result.Gen = append(result.Gen, tsconfigRule)
		result.Imports = append(result.Imports, info)
		result.RelsToIndex = append(result.RelsToIndex, ts.tsPackageInfoToRelsToIndex(cfg, args, info)...)
		emittedInfos = append(emittedInfos, info)
	}

	// args.Rel's own files resolve to the nearest package.json at or above
	// it; when args.Rel has none locally that is in an ancestor Bazel
	// package, reached through the js_library it generates for it. Only
	// request it once a ts_config was actually emitted here, so the ancestor
	// does not keep a library nothing uses.
	if cfg.GetTsConfigPackageDepsEnabled() && !hasBaseLocal && len(emittedInfos) > 0 {
		if scopeRel, found := tsPackageJsonDir(args.Rel); found {
			if l, err := ts.packageScopeLabel(cfg, args, scopeRel); err == nil {
				for _, info := range emittedInfos {
					info.staticDeps = append(info.staticDeps, &l)
				}
			} else {
				BazelLog.Warnf("//%s cannot include %s in its ts_config: %v",
					args.Rel, path.Join(scopeRel, NpmPackageFilename), err)
			}
		}
	}
}

func (ts *typeScriptLang) collectTsConfigImports(cfg *JsGazelleConfig, args language.GenerateArgs, tsconfig *typescript.TsConfig) []ImportStatement {
	var imports []ImportStatement

	SourcePath := path.Join(tsconfig.ConfigDir, tsconfig.ConfigName)

	for _, ext := range tsconfig.Extends {
		if !cfg.IsImportIgnored(ext) {
			imports = append(imports, ImportStatement{
				ImportSpec: resolve.ImportSpec{
					Lang: LanguageName,
					Imp:  toImportSpecPath("", SourcePath, ext),
				},
				ImportPath: ext,
				SourcePath: SourcePath,
			})
		}
	}

	for _, t := range tsconfig.Types {
		if !cfg.IsImportIgnored(t) {
			imp := t
			isLocalRef := len(t) > 0 && (t[0] == '.' || t[0] == '/')
			if isLocalRef {
				imp = toImportSpecPath("", SourcePath, t)
			}
			imports = append(imports, ImportStatement{
				ImportSpec: resolve.ImportSpec{
					Lang: LanguageName,
					Imp:  imp,
				},
				ImportPath: t,
				SourcePath: SourcePath,
				TypesOnly:  true,
			})

			// Process the discovered "types" imports to find any of their
			// depednencies which should also be included
			if isLocalRef {
				parsed := ts.collectImports(cfg, cache.Get(args.Config), args.Config.RepoRoot, imp)
				imports = append(imports, parsed.Imports...)
			}
		}
	}

	for _, reference := range tsconfig.References {
		referenceFile := "tsconfig.json"
		referenceDir := "."
		if strings.HasSuffix(reference, ".json") {
			referenceFile = reference
		} else {
			referenceDir = reference
		}

		imp := path.Join(referenceDir, referenceFile)
		if cfg.IsImportIgnored(imp) {
			continue
		}

		imports = append(imports, ImportStatement{
			ImportSpec: resolve.ImportSpec{
				Lang: LanguageName,
				Imp:  imp,
			},
			ImportPath: reference,
			SourcePath: SourcePath,
		})
	}

	return imports
}

func (ts *typeScriptLang) addTsProtoRules(cfg *JsGazelleConfig, args language.GenerateArgs, result *language.GenerateResult) {
	protoLibraries, emptyLibraries := proto.GetProtoLibraries(args, result)

	// Generate one ts_proto_library() per proto_library()
	for _, protoLibrary := range protoLibraries {
		ruleName := cfg.RenderTsProtoLibraryName(protoLibrary.Name())
		ts.addTsProtoRule(cfg, args, protoLibrary, ruleName, result)
	}

	// Remove any ts_proto_library() targets associated with now-empty proto_library() targets
	for _, emptyLibrary := range emptyLibraries {
		ruleName := cfg.RenderTsProtoLibraryName(emptyLibrary.Name())
		ruleUtils.RemoveRule(args, ruleName, sourceRuleKinds, result)
	}
}

func (ts *typeScriptLang) addTsProtoRule(cfg *JsGazelleConfig, args language.GenerateArgs, protoLibrary *rule.Rule, ruleName string, result *language.GenerateResult) {
	protoRuleLabel := label.New("", args.Rel, protoLibrary.Name())
	protoRuleLabelStr := protoRuleLabel.Rel("", args.Rel)

	tsProtoLibrary := rule.NewRule(TsProtoLibraryKind, ruleName)
	tsProtoLibrary.SetAttr("proto", protoRuleLabelStr)

	node_modules := ts.pnpmProjects.GetProject(args.Rel)
	if node_modules != nil {
		node_modulesLabel := label.New("", node_modules.Pkg(), cfg.npmLinkAllTargetName)
		node_modulesLabelStr := node_modulesLabel.Rel("", args.Rel)
		tsProtoLibrary.SetAttr("node_modules", node_modulesLabelStr)
	}

	sourceFiles := protoLibrary.AttrStrings("srcs")

	// Persist the proto_library(srcs)
	tsProtoLibrary.SetAttr("proto_srcs", sourceFiles)

	protoImports, err := ts.collectProtoImports(cfg, args, sourceFiles)
	if err != nil {
		common.GenerationErrorf(args.Config, "Proto import collection error: %v", err)
		return
	}

	// Setting groupName to "" here makes sense, since proto files don't pull information from tsconfig
	imports := newTsProjectInfo("")
	for _, impt := range protoImports {
		imports.AddImport(impt)
	}

	relsToIndex := make([]string, 0, imports.imports.Size())
	for it := imports.imports.Iterator(); it.Next(); {
		relsToIndex = append(relsToIndex, it.Value().Imp)
	}

	result.Gen = append(result.Gen, tsProtoLibrary)
	result.Imports = append(result.Imports, imports)
	result.RelsToIndex = append(result.RelsToIndex, relsToIndex...)

	BazelLog.Infof("add rule '%s' '%s:%s'", tsProtoLibrary.Kind(), args.Rel, tsProtoLibrary.Name())
}

func hasTranspiledSources(sourceFiles *treeset.Set[string]) bool {
	return sourceFiles.Any(func(_ int, f string) bool {
		return isTranspiledSourceFileType(f)
	})
}

func setToSlice(s map[string]struct{}) []string {
	if len(s) == 0 {
		return nil
	}
	out := make([]string, 0, len(s))
	for k := range s {
		out = append(out, k)
	}
	return out
}

func (ts *typeScriptLang) addProjectRule(cfg *JsGazelleConfig, tsconfigRel string, tsconfig *typescript.TsConfig, args language.GenerateArgs, group *TargetGroup, targetName string, sourceFiles, genFiles, assetFiles, dataFiles []string, result *language.GenerateResult) (*rule.Rule, error) {
	// Check for name-collisions with the rule being generated.
	colError := ruleUtils.CheckCollisionErrors(targetName, TsProjectKind, sourceRuleKinds, args)
	if colError != nil {
		return nil, fmt.Errorf("%v "+
			"Use the '# aspect:%s' directive to change the naming convention.\n\n"+
			"For example:\n"+
			"\t# aspect:%s {dirname}_js\n"+
			"\t# aspect:%s {dirname}_js_tests",
			colError.Error(),
			Directive_LibraryNamingConvention,
			Directive_LibraryNamingConvention,
			Directive_TestsNamingConvention,
		)
	}

	// Project data combined from all files.
	info := newTsProjectInfo(group.name)

	for _, f := range sourceFiles {
		info.sources.Add(f)
	}
	for _, f := range genFiles {
		info.sources.Add(f)
	}

	// Asset files collected via custom asset globs. Added to the sources, never
	// parsed, and emitted as `assets` of a ts_project or `srcs` of a js_library.
	customAssets := make(map[string]struct{}, len(assetFiles))
	for _, f := range assetFiles {
		customAssets[f] = struct{}{}
		info.sources.Add(f)
	}

	// Parse source files, do not parse generated files that are not source files.
	// Collect syntax errors and report them after the (parallel, unordered) parse
	// completes, sorted by file, so the output is deterministic.
	var syntaxErrors []string
	for result := range ts.parseFiles(cfg, args, sourceFiles) {
		if result.Error != nil {
			return nil, result.Error
		}

		for _, msg := range result.SyntaxErrors {
			syntaxErrors = append(syntaxErrors, fmt.Sprintf("%s: syntax error: %s", result.SourcePath, msg))
		}

		for _, sourceImport := range result.Imports {
			info.AddImport(sourceImport)
		}

		for _, sourceModule := range result.Modules {
			ts.addModuleDeclaration(sourceModule, &label.Label{
				Name:     targetName,
				Repo:     args.Config.RepoName,
				Pkg:      args.Rel,
				Relative: false,
			})
		}
	}
	reportSyntaxErrors(syntaxErrors)

	// tsconfig 'jsx' options implying a dependency on react
	if tsconfig != nil && tsconfig.Jsx.IsReact() && info.HasTsx() {
		info.AddImport(ImportStatement{
			ImportSpec: resolve.ImportSpec{
				Lang: LanguageName,
				Imp:  "react",
			},
			ImportPath: string(tsconfig.Jsx),
			SourcePath: joinPkg(tsconfig.ConfigDir, tsconfig.ConfigName),
		})
	}

	// Data file lookup map. Workspace path => local path
	dataFileWorkspacePaths := make(map[string]string, len(dataFiles))
	for _, dataFile := range dataFiles {
		dataFileWorkspacePaths[joinPkg(args.Rel, dataFile)] = dataFile
	}

	// Add any imported data files as sources.
	for it := info.imports.Iterator(); it.Next(); {
		importStatement := it.Value()
		workspacePath := importStatement.Imp

		// If the imported path is a file that can be compiled as ts source
		// then add it to the importedDataFiles to be included in the srcs.
		// Remove it from the dataFiles to signify that it is now a "source" file
		// owned by this target.
		if dataFile, ok := dataFileWorkspacePaths[workspacePath]; ok {
			if isDataFileExt(path.Ext(dataFile)) || cfg.CollectAssetsFrom(importStatement.Kind) {
				info.sources.Add(dataFile)
				if dataIdx := slices.Index(dataFiles, dataFile); dataIdx != -1 {
					dataFiles = slices.Delete(dataFiles, dataIdx, dataIdx+1)
				}
			}
		}
	}

	// Imports declared on this target group (see [Directive_Import]), minus any js_ignore_imports
	// matches against the specifier as written. They are resolved alongside parsed imports, with
	// a nearest import walking up the directory tree (see resolveNearestImport). They are added once
	// parsed imports have claimed local data files, since a declared import only adds a dep, and
	// are skipped when a source file already imports them.
	for _, declared := range group.imports {
		if cfg.IsImportIgnored(declared.spec) {
			continue
		}
		imp := ImportStatement{
			ImportSpec: resolve.ImportSpec{
				Lang: LanguageName,
				Imp:  declared.id,
			},
			ImportPath: declared.id,
			// Not a file: name the directive so an unresolved import points at what declared it
			SourcePath: "# gazelle:" + Directive_Import,
			// Always optional. A directive cascades to every sub-package, so "no provider here"
			// is the common case rather than an error.
			Optional: true,
			Nearest:  declared.nearest,
		}
		if !info.imports.Contains(imp) {
			info.AddImport(imp)
		}
	}

	// A rule of the same name might already exist
	existing := ruleUtils.GetFileRuleByName(args, targetName)

	ruleKind := TsProjectKind
	if !hasTranspiledSources(info.sources) {
		ruleKind = JsLibraryKind
	}
	sourceRule := rule.NewRule(ruleKind, targetName)

	if ruleKind == JsLibraryKind && existing != nil {
		if err := dropJsLibraryAssets(args, existing, targetName, info, customAssets); err != nil {
			return nil, err
		}
	}

	// TODO: this seems like a hack...
	// Gazelle should support new rules changing the type of existing rules?
	if existing != nil && existing.Kind() != ruleKind {
		existing.SetKind(ruleKind)
	}

	sourceRule.SetPrivateAttr("ts_project_info", info)
	if ruleKind == TsProjectKind {
		var assets []string
		srcFiles := make([]string, 0, info.sources.Size())
		for it := info.sources.Iterator(); it.Next(); {
			sourceFile := it.Value()
			_, isCustomAsset := customAssets[sourceFile]
			if !isCustomAsset && (isSourceFileExt(path.Ext(sourceFile)) || isDataFileExt(path.Ext(sourceFile))) {
				srcFiles = append(srcFiles, sourceFile)
			} else {
				assets = append(assets, sourceFile)
			}
		}
		sourceRule.SetAttr("srcs", srcFiles)
		if len(assets) > 0 {
			sourceRule.SetAttr("assets", assets)
		} else {
			sourceRule.DelAttr("assets")
		}
	} else {
		// js_library has no `assets` attribute, so non-source files and js_asset_files matches
		// are `srcs`. That needs gazelle to own the target's `srcs` with no `assets` left (only a
		// rule of the kind js_library is mapped to keeps them, see dropJsLibraryAssets), so
		// js_asset_files matches are an error for an existing rule that is kept, has pinned `srcs`
		// or has `assets`.
		if len(customAssets) > 0 && existing != nil &&
			(existing.ShouldKeep() || srcsArePinned(existing) || existing.Attr("assets") != nil) {
			assets := setToSlice(customAssets)
			slices.Sort(assets)
			return nil, fmt.Errorf(
				"target %q has no transpiled sources and resolves to %s, and its existing rule is kept, "+
					"has pinned \"srcs\" or has \"assets\", so the %q matches %s can't be added to its \"srcs\"; "+
					"narrow the %q glob so it doesn't match here, or let gazelle own the rule by removing its "+
					"\"# keep\", pinned \"srcs\" or \"assets\"",
				targetName, JsLibraryKind, Directive_AssetFiles, strings.Join(assets, ", "), Directive_AssetFiles,
			)
		}
		sourceRule.SetAttr("srcs", info.sources.Values())
	}

	if group.testonly {
		sourceRule.SetAttr("testonly", true)
	}

	if len(group.visibility) > 0 {
		sourceRule.SetAttr("visibility", group.visibility)
	}

	// Manage the ts_project(isolated_typecheck) attribute
	if ruleKind == TsProjectKind {
		if tsconfig != nil && tsconfig.IsolatedDeclarations != nil {
			// Assign if specified in the tsconfig
			sourceRule.SetAttr("isolated_typecheck", *tsconfig.IsolatedDeclarations)
		}
	} else {
		sourceRule.DelAttr("isolated_typecheck")
	}

	// If the rule kind is not a ts_project rule then delete all tsconfig related attributes.
	// Delete from the existing rule if it exists to bypass any merge/#keep logic related to ts_project.
	if ruleKind != TsProjectKind {
		deleteFrom := sourceRule
		if existing != nil {
			deleteFrom = existing
		}
		for _, attr := range tsProjectReflectedConfigAttributes {
			deleteFrom.DelAttr(attr)
		}
	} else if cfg.GetTsConfigGenerationEnabled(group.name) {
		// If generating ts_config() targets also set the ts_project(tsconfig) and related attributes
		// unless they have been explicitly opted out of being reflected.

		if !cfg.IsTsConfigIgnored(group.name, "tsconfig") {
			if tsconfig != nil {
				tsconfigLabel := label.New("", tsconfigRel, cfg.RenderTsConfigName(tsconfig.ConfigName))
				tsconfigLabel = tsconfigLabel.Rel("", args.Rel)

				sourceRule.SetAttr("tsconfig", tsconfigLabel.BzlExpr())
			} else {
				sourceRule.DelAttr("tsconfig")
			}
		}

		// Reflect the tsconfig allowJs in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "allow_js") {
			if tsconfig != nil && tsconfig.AllowJs != nil {
				sourceRule.SetAttr("allow_js", *tsconfig.AllowJs)
			} else {
				sourceRule.DelAttr("allow_js")
			}
		}

		// Reflect the tsconfig composite in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "composite") {
			if tsconfig != nil && tsconfig.Composite != nil {
				sourceRule.SetAttr("composite", *tsconfig.Composite)
			} else {
				sourceRule.DelAttr("composite")
			}
		}

		// Reflect the tsconfig declaration in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "declaration") {
			if tsconfig != nil && tsconfig.Declaration != nil {
				sourceRule.SetAttr("declaration", *tsconfig.Declaration)
			} else {
				sourceRule.DelAttr("declaration")
			}
		}

		// Reflect the tsconfig declarationMap in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "declaration_map") {
			if tsconfig != nil && tsconfig.DeclarationMap != nil {
				sourceRule.SetAttr("declaration_map", *tsconfig.DeclarationMap)
			} else {
				sourceRule.DelAttr("declaration_map")
			}
		}

		// Reflect the tsconfig emitDeclarationOnly in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "emit_declaration_only") {
			if tsconfig != nil && tsconfig.DeclarationOnly != nil {
				sourceRule.SetAttr("emit_declaration_only", *tsconfig.DeclarationOnly)
			} else {
				sourceRule.DelAttr("emit_declaration_only")
			}
		}

		// Reflect the tsconfig sourceMap in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "source_map") {
			if tsconfig != nil && tsconfig.SourceMap != nil {
				sourceRule.SetAttr("source_map", *tsconfig.SourceMap)
			} else {
				sourceRule.DelAttr("source_map")
			}
		}

		// Reflect the tsconfig incremental in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "incremental") {
			if tsconfig != nil && tsconfig.Incremental != nil {
				sourceRule.SetAttr("incremental", *tsconfig.Incremental)
			} else {
				sourceRule.DelAttr("incremental")
			}
		}

		// Reflect the tsconfig tsBuildInfoFile in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "ts_build_info_file") {
			if tsconfig != nil && tsconfig.TsBuildInfoFile != "" {
				sourceRule.SetAttr("ts_build_info_file", tsconfig.TsBuildInfoFile)
			} else {
				sourceRule.DelAttr("ts_build_info_file")
			}
		}

		// Reflect the tsconfig noEmit in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "no_emit") {
			if tsconfig != nil && tsconfig.NoEmit != nil {
				sourceRule.SetAttr("no_emit", *tsconfig.NoEmit)
			} else {
				sourceRule.DelAttr("no_emit")
			}
		}

		// Reflect the tsconfig resolveJsonModule in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "resolve_json_module") {
			if tsconfig != nil && tsconfig.ResolveJsonModule != nil {
				sourceRule.SetAttr("resolve_json_module", *tsconfig.ResolveJsonModule)
			} else {
				sourceRule.DelAttr("resolve_json_module")
			}
		}

		// Reflect the tsconfig preserveJsx in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "preserve_jsx") {
			if tsconfig != nil && tsconfig.Jsx != typescript.JsxNone {
				sourceRule.SetAttr("preserve_jsx", tsconfig.Jsx == typescript.JsxPreserve)
			} else {
				sourceRule.DelAttr("preserve_jsx")
			}
		}

		// Reflect the tsconfig outDir in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "out_dir") {
			if tsconfig != nil && tsconfig.OutDir != "" && tsconfig.OutDir != "." {
				sourceRule.SetAttr("out_dir", tsconfig.OutDir)
			} else {
				sourceRule.DelAttr("out_dir")
			}
		}

		// Reflect the tsconfig declarationDir in the ts_project rule
		if !cfg.IsTsConfigIgnored(group.name, "declaration_dir") {
			if tsconfig != nil && tsconfig.DeclarationDir != nil {
				sourceRule.SetAttr("declaration_dir", *tsconfig.DeclarationDir)
			} else {
				sourceRule.DelAttr("declaration_dir")
			}
		}

		// Reflect the tsconfig rootDir in the ts_project rule.
		// rules_ts computes the effective rootDir as (package + root_dir), so
		// root_dir must be relative to the package, not the workspace root.
		if !cfg.IsTsConfigIgnored(group.name, "root_dir") {
			pkgRelRootDir := "."
			if tsconfig != nil {
				pkgRelRootDir = tsconfigRootDirRelative(tsconfig.ConfigDir, tsconfig.RootDir, args.Rel)
			}
			if pkgRelRootDir != "" && pkgRelRootDir != "." {
				sourceRule.SetAttr("root_dir", pkgRelRootDir)
			} else {
				sourceRule.DelAttr("root_dir")
			}
		}
	} else {
		// Otherwise when not generating ts_config() targets assign the existing attribute
		// values to keep them instead of gazelle removing them on "merge".
		if existing != nil {
			for _, attr := range tsProjectReflectedConfigAttributes {
				if !cfg.IsTsConfigIgnored(group.name, attr) && existing.Attr(attr) != nil {
					sourceRule.SetAttr(attr, existing.Attr(attr))
				}
			}
		}
	}

	result.Gen = append(result.Gen, sourceRule)
	result.Imports = append(result.Imports, info)
	result.RelsToIndex = append(result.RelsToIndex, ts.tsPackageInfoToRelsToIndex(cfg, args, info)...)

	BazelLog.Infof("add rule '%s' '%s:%s'", sourceRule.Kind(), args.Rel, sourceRule.Name())

	return sourceRule, nil
}

type parseResult struct {
	SourcePath string
	Imports    []ImportStatement
	Modules    []string
	Error      error

	// SyntaxErrors holds parser diagnostics for the file. These are reported but
	// not fatal: the file's imports may be incomplete (oxc has no error recovery
	// and bails on a syntax error), but generation continues.
	SyntaxErrors []string
}

func (ts *typeScriptLang) collectProtoImports(cfg *JsGazelleConfig, args language.GenerateArgs, sourceFiles []string) ([]ImportStatement, error) {
	var results []ImportStatement

	for _, sourceFile := range sourceFiles {
		imports, err := proto.GetProtoImports(path.Join(args.Dir, sourceFile))
		if err != nil {
			return nil, fmt.Errorf("Error parsing .proto file %q: %v", sourceFile, err)
		}

		for _, imp := range imports {
			if proto.IsRulesTsProtoBuiltin(imp) {
				if BazelLog.IsTraceEnabled() {
					BazelLog.Tracef("Proto import builtin: %q", imp)
				}
				continue
			}

			if cfg.IsImportIgnored(imp) {
				if BazelLog.IsTraceEnabled() {
					BazelLog.Tracef("Proto import ignored: %q", imp)
				}
				continue
			}

			workspacePath := toImportSpecPath("", sourceFile, imp)
			workspacePath = strings.TrimSuffix(workspacePath, ".proto")
			workspacePath = workspacePath + "_pb"

			results = append(results, ImportStatement{
				ImportSpec: resolve.ImportSpec{
					Lang: LanguageName,
					Imp:  workspacePath,
				},
				ImportPath: imp,
				SourcePath: sourceFile,
			})
		}
	}

	return results, nil
}

func (ts *typeScriptLang) parseFiles(cfg *JsGazelleConfig, args language.GenerateArgs, sourceFiles []string) chan parseResult {
	parserCache := cache.Get(args.Config)
	rel := args.Rel
	repoRoot := args.Config.RepoRoot

	// Filter out non-JS/TS files (e.g. .json) that can't be parsed for imports.
	parsableFiles := make([]string, 0, len(sourceFiles))
	for _, f := range sourceFiles {
		if isSourceFileExt(path.Ext(f)) {
			parsableFiles = append(parsableFiles, f)
		}
	}

	return common.Parallelize(parsableFiles, func(sourcePath string) parseResult {
		return ts.collectImports(cfg, parserCache, repoRoot, joinPkg(rel, sourcePath))
	})
}

func (ts *typeScriptLang) collectImports(cfg *JsGazelleConfig, parserCache cache.Cache, rootDir, sourcePath string) parseResult {
	parseResults, err := parseSourceFile(parserCache, rootDir, sourcePath)

	result := parseResult{
		SourcePath:   sourcePath,
		Error:        err,
		Imports:      make([]ImportStatement, 0, len(parseResults.Imports)+len(parseResults.JSXImports)+len(parseResults.URLImports)),
		Modules:      parseResults.Modules,
		SyntaxErrors: parseResults.Errors,
	}

	processImports := func(imports []string, absolutePathBase string, kind ImportKind) {
		for _, rawImportPath := range imports {
			importPath := stripImportQuery(rawImportPath)
			if importPath == "" {
				continue
			}

			if cfg.IsImportIgnored(importPath) {
				if BazelLog.IsTraceEnabled() {
					BazelLog.Tracef("%q (%s) import of %q ignored", sourcePath, LanguageName, importPath)
				}
				continue
			}

			workspacePath := toImportSpecPath(absolutePathBase, sourcePath, importPath)

			// Record all imports. Maybe local, maybe data, maybe in other BUILD etc.
			result.Imports = append(result.Imports, ImportStatement{
				ImportSpec: resolve.ImportSpec{
					Lang: LanguageName,
					Imp:  workspacePath,
				},
				ImportPath: importPath,
				SourcePath: sourcePath,
				Kind:       kind,
			})

			if BazelLog.IsTraceEnabled() {
				BazelLog.Tracef("%q (%s) imports %q (via %q)", sourcePath, LanguageName, workspacePath, importPath)
			}
		}
	}

	processImports(parseResults.Imports, "", ImportKindImport)
	if cfg.collectAssetJsx {
		// Find the pnpm project (package.json location) for this source file.
		// Absolute JSX element imports (starting with /) are resolved relative to the package.json directory.
		//  Rspack: https://rsbuild.dev/config/server/public-dir
		var jsxAbsoluteBase string
		if project := ts.pnpmProjects.GetProject(sourcePath); project != nil {
			jsxAbsoluteBase = project.Pkg()
		}

		// JSX element absolute paths (starting with /) are resolved relative to jsxAbsoluteBase
		processImports(parseResults.JSXImports, jsxAbsoluteBase, ImportKindJsx)
	}
	if cfg.collectAssetURL {
		// URL imports treat bare paths as relative to the source file.
		processImports(parseResults.URLImports, ".", ImportKindURL)
	}

	return result
}

// Parse the passed file for import statements.
func parseSourceFile(parserCache cache.Cache, rootDir, filePath string) (parser.ParseResult, error) {
	BazelLog.Tracef("ParseImports(%s): %s", LanguageName, filePath)

	var p parser.ParseResult
	r, _, err := parserCache.LoadOrStoreFile(rootDir, filePath, "js.ParseSource", func(filePath string, content []byte) (any, error) {
		return parser.ParseSource(filePath, content)
	})

	if r != nil {
		p = r.(parser.ParseResult)
	}

	return p, err
}

func init() {
	// TODO: don't expose 'gob' cache serialization here
	gob.Register(parser.ParseResult{})
	gob.Register(node.PackageJson{})
}

// reportSyntaxErrors prints parser diagnostics to stderr. The JS parser (oxc)
// has no error recovery, so a file with a syntax error yields no imports and
// its dependencies would otherwise be silently dropped; surfacing the errors
// tells the user why a file's deps may be missing. Written to stderr (not
// stdout) because Gazelle's print/diff modes use stdout for the generated BUILD
// content. Sorted for deterministic output across the parallel parse.
func reportSyntaxErrors(syntaxErrors []string) {
	if len(syntaxErrors) == 0 {
		return
	}
	slices.Sort(syntaxErrors)
	for _, msg := range syntaxErrors {
		fmt.Fprintln(os.Stderr, msg)
	}
}

func (ts *typeScriptLang) addFileLabel(importPath string, label *label.Label) {
	existing := ts.fileLabels[importPath]

	if existing != nil && isDeclarationFileType(existing.Name) {
		// Can not have two imports (such as .js and .d.ts) from different labels
		if isDeclarationFileType(label.Name) && !existing.Equal(*label) {
			BazelLog.Fatalf("Duplicate file label %q from %v and %v", importPath, existing, label)
		}

		// Prefer the non-declaration file
		return
	}

	// Otherwise overwrite the existing non-declaration version
	ts.fileLabels[importPath] = label
}

func (ts *typeScriptLang) addModuleDeclaration(module string, moduleLabel *label.Label) {
	ts.moduleTypes[module] = append(ts.moduleTypes[module], moduleLabel)
}

// tsconfigRootDirRelative returns the tsconfig rootDir relative to pkgRel.
// rootDir is interpreted relative to tsconfigDir (the tsconfig file's directory),
// per the TypeScript spec.
func tsconfigRootDirRelative(tsconfigDir, rootDir, pkgRel string) string {
	if rootDir == "" {
		return "."
	}
	wsRelRootDir := path.Join(tsconfigDir, rootDir)
	if pkgRel == "" {
		return wsRelRootDir
	}
	if strings.HasPrefix(wsRelRootDir, pkgRel+"/") {
		return wsRelRootDir[len(pkgRel)+1:]
	}
	return "."
}

// path.Join() for cases where the 2 parts are already normalized and simply need concatenation.
func joinPkg(pkg, rel string) string {
	if pkg == "" {
		return rel
	}
	// rel is already workspace-relative and should not need path cleaning.
	return pkg + "/" + rel
}

// ancestorRels yields rel followed by each of its ancestor directories, ending with the workspace root ("").
func ancestorRels(rel string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for {
			if !yield(rel) || rel == "" {
				return
			}
			base, _ := path.Split(rel)
			rel = strings.TrimSuffix(base, "/")
		}
	}
}

// toImportPaths returns an iterator over all paths that the file p can be imported as.
//
// A transpiled source such as x.ts is importable by its own path, as TypeScript
// (allowImportingTsExtensions), Node type stripping and bundlers accept, and by
// the paths of the files it emits: x.js, x.d.ts and, where the extension is
// implicit, x. A declaration file x.d.ts is importable by its own path and by
// those of the JavaScript it declares. An index file is also importable by its
// directory.
func toImportPaths(p string) iter.Seq[string] {
	// NOTE: this is invoked extremely frequently so it's important to keep it fast and light.
	// Do not cause unnecessary memory allocations such as splitting or slicing strings.
	return func(yield func(string) bool) {
		pExt := path.Ext(p)
		pNoExt := p[:len(p)-len(pExt)]

		if isDeclarationFileType(p) {
			pNoExt := p[:len(pNoExt)-2]

			// The import of the raw dts file
			if !yield(p) {
				return
			}

			// Assume the js extension also exists
			// TODO: don't do that
			if !yield(pNoExt + toJsExt(pExt)) {
				return
			}

			// Without the dts extension
			if isImplicitSourceFileExt(pExt) {
				if !yield(pNoExt) {
					return
				}
			}

			// Directory without the filename
			if strings.HasSuffix(pNoExt, SlashIndexFileName) {
				if !yield(pNoExt[:len(pNoExt)-len(SlashIndexFileName)]) {
					return
				}
			}
		} else if isTranspiledSourceFileExt(pExt) {
			// The source itself and the transpiled files extensions
			if !yield(p) || !yield(pNoExt+toJsExt(pExt)) || !yield(pNoExt+toDtsExt(pExt)) {
				return
			}

			// Without the extension if it is implicit
			if isImplicitSourceFileExt(pExt) {
				if !yield(pNoExt) {
					return
				}
			}

			// Directory without the filename
			if strings.HasSuffix(pNoExt, SlashIndexFileName) {
				if !yield(pNoExt[:len(pNoExt)-len(SlashIndexFileName)]) {
					return
				}
			}
		} else if isSourceFileExt(pExt) {
			// The import of the raw file
			if !yield(p) {
				return
			}

			// Without the extension if it is implicit
			if isImplicitSourceFileExt(pExt) {
				if !yield(pNoExt) {
					return
				}
			}

			// Directory without the filename
			if strings.HasSuffix(pNoExt, SlashIndexFileName) {
				if !yield(pNoExt[:len(pNoExt)-len(SlashIndexFileName)]) {
					return
				}
			}
		} else {
			yield(p)
		}
	}
}

// Collect and persist all possible references to files that can be imported
func (ts *typeScriptLang) collectFileLabels(args language.GenerateArgs) {
	// Generated files from rules such as genrule()
	for _, f := range args.GenFiles {
		// Label referencing that generated file
		genLabel := label.Label{
			Name: f,
			Repo: args.Config.RepoName,
			Pkg:  args.Rel,
		}

		for importPath := range toImportPaths(joinPkg(args.Rel, f)) {
			ts.addFileLabel(importPath, &genLabel)
		}
	}

	for _, f := range args.RegularFiles {
		fileLabel := label.Label{
			Name: f,
			Repo: args.Config.RepoName,
			Pkg:  args.Rel,
		}
		for importPath := range toImportPaths(joinPkg(args.Rel, f)) {
			ts.addFileLabel(importPath, &fileLabel)
		}
	}

	// TODO(jbedard): record other generated non-source files (args.OtherGen, ?)
}

// Add rules representing packages, node_modules etc
func (ts *typeScriptLang) addPackageRules(cfg *JsGazelleConfig, args language.GenerateArgs, result *language.GenerateResult) {
	if ts.pnpmProjects.IsProject(args.Rel) {
		addLinkAllPackagesRule(cfg, args, ts.pnpmProjects.GetProject(args.Rel), result)
	}
}

// Add pnpm rules for a pnpm lockfile.
// Collect pnpm projects and project dependencies from the lockfile.
func (ts *typeScriptLang) addPnpmLockfile(c *config.Config, cfg *JsGazelleConfig, lockfileRel string) {
	BazelLog.Infof("pnpm add %q", lockfileRel)

	parsedCache := cache.Get(c)
	parsedLockfile, _, readErr := parsedCache.LoadOrStoreFile(c.RepoRoot, lockfileRel, "pnpm.ParsePnpmLockFile", func(filePath string, content []byte) (any, error) {
		return pnpm.ParsePnpmLockFileDependencies(content)
	})
	if readErr != nil {
		common.MisconfiguredErrorf(c, "failed to read lockfile %q: %v", lockfileRel, readErr)
		return
	}

	pnpmWorkspace := ts.pnpmProjects.NewWorkspace(lockfileRel)

	for project, packages := range parsedLockfile.(pnpm.WorkspacePackageVersionMap) {
		BazelLog.Debugf("pnpm add %q: project %q ", lockfileRel, project)

		pnpmProject := pnpmWorkspace.AddProject(project)

		for pkg, version := range packages {
			BazelLog.Tracef("pnpm add %q: project %q: package: %q", lockfileRel, project, pkg)

			pnpmProject.AddPackage(pkg, version, &label.Label{
				Repo:     c.RepoName,
				Pkg:      pnpmProject.Pkg(),
				Name:     cfg.npmLinkAllTargetName + "/" + pkg,
				Relative: false,
			})
		}
	}
}

func addLinkAllPackagesRule(cfg *JsGazelleConfig, args language.GenerateArgs, pnpmProject *pnpm.PnpmProject, result *language.GenerateResult) {
	npmLinkAll := rule.NewRule(NpmLinkAllKind, cfg.npmLinkAllTargetName)

	result.Gen = append(result.Gen, npmLinkAll)
	result.Imports = append(result.Imports, newLinkAllPackagesImports())

	// Index the lockfile to discover named imports
	result.RelsToIndex = append(result.RelsToIndex, cfg.pnpmLockRel)

	// Also index the local references which might have symbols defined based on package name.
	for _, rel := range pnpmProject.GetLocalReferences() {
		result.RelsToIndex = append(result.RelsToIndex, rel)
	}

	BazelLog.Infof("add rule '%s' '%s:%s'", npmLinkAll.Kind(), args.Rel, npmLinkAll.Name())
}

// dropJsLibraryAssets removes the `assets` attribute from existing, a rule the target generates as
// a js_library, which has no `assets` attribute and doesn't merge one. It applies to a ts_project,
// or the kind it is mapped to, becoming a js_library, and to a rule of the kind js_library itself
// with `assets`.
// A rule of the kind js_library is mapped to may accept `assets`, so it is left alone, even when
// ts_project maps to the same kind. The removal is gazelle's own merge of `assets` alone: every
// entry not marked `# keep` goes, and the target's current files reach `srcs` through generation.
//
// It returns an error rather than leave a rule Bazel rejects, or drop files silently, when the
// merge can't remove `assets` (the rule, attribute or an entry is kept, or the value is not a
// plain list), or when pinned `srcs` don't hold a removed entry that is still one of the target's
// files. js_asset_files matches are left to that directive's own check, so the user sees one
// error for them. existing may already be modified by the merge when an error is returned; a
// generation error stops before any BUILD file is written.
func dropJsLibraryAssets(args language.GenerateArgs, existing *rule.Rule, targetName string, info *TsProjectInfo, customAssets map[string]struct{}) error {
	if existing.Attr("assets") == nil {
		return nil
	}
	if mapped := args.Config.KindMap[JsLibraryKind].KindName; mapped != "" && existing.Kind() == mapped {
		return nil
	}
	if !isKind(args.Config, existing, TsProjectKind) && existing.Kind() != JsLibraryKind {
		return nil
	}

	var dropped []string
	if list, isList := existing.Attr("assets").(*bzl.ListExpr); isList {
		for _, e := range list.List {
			if str, ok := e.(*bzl.StringExpr); ok && !rule.ShouldKeep(e) {
				if name, inPackage, _ := packageFile(args, str.Value); inPackage {
					dropped = append(dropped, name)
				}
			}
		}
		rule.MergeRules(rule.NewRule(JsLibraryKind, targetName), existing, map[string]bool{"assets": true}, args.File.Path)
	}
	if existing.Attr("assets") != nil {
		return fmt.Errorf(
			"target %q in %q has no transpiled sources and resolves to a %s, which has no \"assets\" "+
				"attribute, and gazelle can't remove its \"assets\" because they are kept or not a plain list; "+
				"move them into \"srcs\" marked # keep, or remove them",
			targetName, "//"+args.Rel, JsLibraryKind,
		)
	}

	if !srcsArePinned(existing) {
		return nil
	}
	var current []string
	for _, f := range dropped {
		if _, isCustomAsset := customAssets[f]; !isCustomAsset && info.sources.Contains(f) {
			current = append(current, f)
		}
	}
	if len(current) == 0 {
		return nil
	}
	pinned := pinnedSrcFiles(args, existing)
	var unplaced []string
	for _, f := range current {
		if !pinned[f] {
			unplaced = append(unplaced, f)
		}
	}
	if len(unplaced) > 0 {
		slices.Sort(unplaced)
		unplaced = slices.Compact(unplaced)
		return fmt.Errorf(
			"target %q in %q has no transpiled sources and resolves to a %s, which has no \"assets\" "+
				"attribute, and its pinned \"srcs\" don't list its assets %s; add them to \"srcs\", or remove the imports that need them",
			targetName, "//"+args.Rel, JsLibraryKind, strings.Join(unplaced, ", "),
		)
	}
	return nil
}

// pinnedSrcFiles returns the files r's pinned `srcs` certainly hold: entries of plain lists,
// through `+` and parentheses, that name a file in this package in the main repository (see
// packageFile). A glob, a select() or a variable adds nothing, since gazelle can't evaluate them
// exactly as Bazel does, so a file listed only there counts as not held and the caller reports it
// rather than risk dropping it.
func pinnedSrcFiles(args language.GenerateArgs, r *rule.Rule) map[string]bool {
	files := make(map[string]bool)
	var add func(e bzl.Expr)
	add = func(e bzl.Expr) {
		switch e := e.(type) {
		case *bzl.ListExpr:
			for _, item := range e.List {
				if str, ok := item.(*bzl.StringExpr); ok {
					if name, inPackage, mainRepo := packageFile(args, str.Value); inPackage && mainRepo {
						files[name] = true
					}
				}
			}
		case *bzl.BinaryExpr:
			if e.Op == "+" {
				add(e.X)
				add(e.Y)
			}
		case *bzl.ParenExpr:
			add(e.X)
		}
	}
	add(r.Attr("srcs"))
	return files
}

// packageFile reads s, an entry of a `srcs` or `assets` list, with Bazel's label syntax, by
// structure rather than with gazelle's label parser, which rejects names Bazel accepts such as
// non-ASCII ones. name is the package-relative file s names, and inPackage reports whether s
// names a file in the package being generated, whatever its repository:
//   - a plain path such as `logo.svg`, or `@icons/logo.svg` (a file in an `@`-named directory,
//     which has no `//`), names that file;
//   - `:logo.svg` names a file in this package;
//   - `//pkg:logo.svg`, or `//pkg` for `//pkg:pkg`, names a file when pkg is this package.
//
// mainRepo reports whether s is certainly in the main repository: it has no repository, or the
// empty apparent or canonical one (`@//`, `@@//`). The main repository can also go by names
// gazelle can't be sure of (the module name, a module's `repo_name`, a WORKSPACE name), so
// callers that must not drop a file treat a label in this package as this package's file
// whatever its repository, and callers that must not claim a file require mainRepo too.
func packageFile(args language.GenerateArgs, s string) (name string, inPackage, mainRepo bool) {
	repo, rest := "", s
	if strings.HasPrefix(s, "@") {
		i := strings.Index(s, "//")
		if i < 0 {
			return s, true, true
		}
		repo, rest = strings.TrimPrefix(s[1:i], "@"), s[i:]
	}
	mainRepo = repo == ""

	switch {
	case strings.HasPrefix(rest, ":"):
		return rest[1:], true, mainRepo
	case strings.HasPrefix(rest, "//"):
		pkg, target, hasTarget := strings.Cut(rest[2:], ":")
		if !hasTarget {
			target = path.Base(pkg)
		}
		return target, pkg == args.Rel, mainRepo
	default:
		return s, true, true
	}
}

// srcsArePinned reports whether the srcs attribute is user-pinned and gazelle will not overwrite it.
func srcsArePinned(r *rule.Rule) bool {
	srcs := r.Attr("srcs")
	if srcs == nil {
		return false
	}
	if _, ok := srcs.(*bzl.ListExpr); !ok {
		return true
	}
	// Only honor AssignExpr-level `# keep`; RHS-placed keeps aren't round-tripped by gazelle.
	return commentsHaveKeep(r.AttrComments("srcs"))
}

// commentsHaveKeep reports whether any `# keep` comment is present in c.
func commentsHaveKeep(c *bzl.Comments) bool {
	if c == nil {
		return false
	}
	return hasKeepToken(c.Before) || hasKeepToken(c.Suffix)
}

func hasKeepToken(cs []bzl.Comment) bool {
	for _, cm := range cs {
		text := strings.TrimSpace(strings.TrimPrefix(cm.Token, "#"))
		if text == "keep" || strings.HasPrefix(text, "keep: ") {
			return true
		}
	}
	return false
}

// keptSrcs yields string values in a srcs ListExpr that carry a `# keep` comment.
func keptSrcs(expr bzl.Expr) iter.Seq[string] {
	return func(yield func(string) bool) {
		list, ok := expr.(*bzl.ListExpr)
		if !ok {
			return
		}
		for _, e := range list.List {
			if !rule.ShouldKeep(e) {
				continue
			}
			str, ok := e.(*bzl.StringExpr)
			if !ok {
				continue
			}
			if !yield(str.Value) {
				return
			}
		}
	}
}

// If the file is ts-compatible transpiled source code that may contain imports
func isTranspiledSourceFileType(f string) bool {
	return isTranspiledSourceFileExt(path.Ext(f)) && !isDeclarationFileType(f)
}

// If the file extension is one which must be transpiled.
// Note caution must be taken if the file extension originated from a file that
// may already be transpiled to a .d.ts file.
func isTranspiledSourceFileExt(ext string) bool {
	switch ext {
	case ".ts", ".cts", ".mts", ".tsx", ".jsx":
		return true
	default:
		return false
	}
}

// If the file is ts-compatible source code that may contain imports
func isSourceFileExt(ext string) bool {
	switch ext {
	case ".ts", ".cts", ".mts", ".tsx", ".jsx", ".js", ".cjs", ".mjs":
		return true
	default:
		return false
	}
}

// A source file extension that does not explicitly declare itself as cjs or mjs so
// it can be imported as if it is either. Node will decide how to interpret
// it at runtime based on other factors.
func isImplicitSourceFileExt(ext string) bool {
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx":
		return true
	default:
		return false
	}
}

func isTsxFileExt(e string) bool {
	switch e {
	case ".tsx", ".jsx":
		return true
	default:
		return false
	}
}

// Importable declaration files that are not compiled
func isDeclarationFileType(f string) bool {
	return strings.HasSuffix(f, ".d.ts") || strings.HasSuffix(f, ".d.mts") || strings.HasSuffix(f, ".d.cts")
}

// Supported data file extensions that typescript can import which may be part of tsc compilation/type-checking
func isDataFileExt(e string) bool {
	return e == ".json"
}

func jsExt(e string) (string, bool) {
	switch e {
	case ".ts", ".tsx", ".jsx":
		return ".js", true
	case ".cts":
		return ".cjs", true
	case ".mts":
		return ".mjs", true
	case ".js", ".cjs", ".mjs", ".json":
		return e, true
	default:
		return ".js", false
	}
}

func dtsExt(e string) (string, bool) {
	switch e {
	case ".ts", ".tsx", ".jsx":
		return ".d.ts", true
	case ".cts":
		return ".d.cts", true
	case ".mts":
		return ".d.mts", true
	default:
		return ".d.ts", false
	}
}

func toJsExt(e string) string {
	js, known := jsExt(e)
	if !known {
		BazelLog.Errorf("Unknown extension %q, assuming it compiles to %q", e, js)
	}
	return js
}

func toDtsExt(e string) string {
	dts, known := dtsExt(e)
	if !known {
		BazelLog.Errorf("Unknown extension %q, assuming it declares %q", e, dts)
	}
	return dts
}

// Normalize the given import statement from a relative path
// to a path relative to the workspace.
// Absolute paths (starting with /) are resolved from the workspace root unless absoluteBase is set.
func toImportSpecPath(absoluteBase, importFrom, importPath string) string {
	importPath = stripImportQuery(importPath)
	if importPath == "" {
		return importPath
	}

	// URLs of any protocol
	if strings.Contains(importPath, "://") {
		return importPath
	}

	// Directory of the importing file (with trailing slash, or "" if no slash).
	// Equivalent to path.Dir(importFrom)+"/" but without allocating.
	importDir := importFrom[:strings.LastIndex(importFrom, "/")+1]

	// Absolute paths starting with / are treated as relative to the importing file's directory
	if importPath[0] == '/' {
		// Normalize multiple leading slashes so we never pass an absolute path into path.Join.
		trimmedImportPath := strings.TrimLeft(importPath, "/")
		// Special case: absoluteBase="." means all paths are source-relative (URL imports)
		if absoluteBase == "." {
			return path.Clean(importDir + trimmedImportPath)
		}
		if absoluteBase != "" {
			return path.Join(absoluteBase, trimmedImportPath)
		}
		return path.Clean(trimmedImportPath)
	}

	// Relative paths are relative to the importing file's directory.
	// Treat bare paths as relative only in URL-import mode (absoluteBase == ".").
	if importPath[0] == '.' || absoluteBase == "." {
		return path.Clean(importDir + importPath)
	}

	// Non-relative imports such as packages, paths depending on `rootDirs` etc.
	// Clean any extra . / .. etc
	return path.Clean(importPath)
}

// toExpandedImportSpecPath normalizes a path tsconfig path expansion returns, which is relative
// to the workspace root, as toImportSpecPath normalizes a bare import path. A leading '.' is part
// of the path, such as a '.gen' directory, never relative to the importing file.
func toExpandedImportSpecPath(p string) string {
	return toImportSpecPath("", "", p)
}

func stripImportQuery(importPath string) string {
	// Some frameworks support query parameters on imports, for example:
	//  Vite: https://v6.vite.dev/guide/assets.html#explicit-inline-handling
	//  Rspack: https://rsbuild.rs/guide/basic/static-assets#inline-assets
	//  SVG: https://www.w3.org/TR/SVG/linking.html#SVGFragmentIdentifiers
	//
	// Node.js subpath imports use a leading '#', e.g. #/foo or #utils — these
	// must not be treated as fragment identifiers:
	//  https://nodejs.org/api/packages.html#subpath-imports
	if queryIndex := strings.IndexAny(importPath, "?#"); queryIndex > 0 {
		importPath = importPath[:queryIndex]
	}

	return importPath
}

// Return the default target name for the given language.GenerateArgs.
// The default target name of a BUILD is the directory name. WHen within the repository
// root which may be outside of version control the default target name is the repository name.
func toDefaultTargetName(args language.GenerateArgs, defaultRootName string) string {
	// The workspace root may be the version control root and non-deterministic
	if args.Rel == "" {
		if args.Config.RepoName != "" {
			return args.Config.RepoName
		} else {
			return defaultRootName
		}
	}

	return path.Base(args.Dir)
}
