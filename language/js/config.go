package gazelle

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"

	common "github.com/aspect-build/aspect-gazelle/common"
	"github.com/bazelbuild/bazel-gazelle/label"
)

// Directives. Keep in sync with documentation in /docs/cli/help/directives.md
const (
	// Directive_TypeScriptExtension represents the directive that controls whether
	// this TypeScript generation is enabled or not. Sub-packages inherit this value.
	// Can be either "enabled" or "disabled". Defaults to "enabled".
	Directive_TypeScriptExtension = "js"
	// En/disable ts_proto_library generation
	Directive_TypeScriptProtoExtension = "js_proto"
	// En/disable ts_config generation
	Directive_TypeScriptConfigExtension = "js_tsconfig"
	// En/disable npm_package generation and when generate
	Directive_NpmPackageExtension = "js_npm_package"
	// Visibility of the primary library targets
	Directive_Visibility = "js_visibility"
	// The pnpm-lock.yaml file.
	Directive_Lockfile = "js_pnpm_lockfile"
	// The tsconfig.json file.
	Directive_TsconfigFile = "js_tsconfig_file"
	// Ignore and do not generate a tsconfig related `ts_project` attribute
	Directive_TypeScriptConfigIgnore = "js_tsconfig_ignore"
	// Add package.json files to generated ts_config deps; emits forwarding
	// ts_config rules in package.json-only dirs. See README for details.
	Directive_TsConfigPackageDeps = "js_tsconfig_package_deps"
	// Directive_IgnoreImports represents the directive that controls the
	// ignored dependencies from the generated targets.
	// Sub-packages extend this value.
	// Ignored imports may be file path globs.
	Directive_IgnoreImports = "js_ignore_imports"
	// Directive_Resolve represents a gazelle:resolve state which supports globs.
	Directive_Resolve = "js_resolve"
	// Directive_ValidateImportStatements represents the directive that controls
	// whether the TypeScript import statements should be validated.
	Directive_ValidateImportStatements = "js_validate_import_statements"
	// Directive_LibraryNamingConvention represents the directive that controls the
	// ts_project naming convention. It interpolates {dirname} with the
	// Bazel package name. E.g. if the Bazel package name is `foo`, setting this
	// to `{dirname}_my_lib` would render to `foo_my_lib`.
	Directive_LibraryNamingConvention = "js_project_naming_convention"
	// The target name for npm_package() rules. See npm_translate_lock(npm_package_target_name)
	Directive_NpmPackageNameConvention = "js_npm_package_target_name"
	// The target name for the ts_proto_library() rules. Interpolates {proto_library} with the name of the proto_library target.
	Directive_ProtoNamingConvention = "js_proto_naming_convention"
	// Directive_TestsNamingConvention represents the directive that controls the ts_project test
	// naming convention. See js_project_naming_convention for more info on
	// the package name interpolation.
	Directive_TestsNamingConvention = "js_tests_naming_convention"
	// Use of npm_package() vs js_library() for the linked npm package target
	Directive_PackageRuleKind = "js_package_rule_kind"
	// The glob for the main library files, excludes files matching Directive_TestFiles.
	Directive_LibraryFiles = "js_files"
	// The glob for test files.
	Directive_TestFiles = "js_test_files"
	// The directive controlling whether asset collection is enabled for import types.
	Directive_Assets = "js_assets"
	// The glob for additional asset files, in addition to assets detected within parsed source files.
	Directive_AssetFiles = "js_asset_files"
	// Declare a dependency on a target that no source file imports explicitly.
	Directive_Import = "js_import"

	// TODO(deprecated): remove - replaced with js_files [group]
	Directive_CustomTargetFiles = "js_custom_files"
	// TODO(deprecated): remove - replaced with js_test_files [group]
	Directive_CustomTargetTestFiles = "js_custom_test_files"
	// TODO(deprecated): remove - replaced with common generation_mode
	Directive_JsGenerationMode = "js_generation_mode"
)

type NpmPackageMode string

const (
	NpmPackageEnabledMode    NpmPackageMode = "enabled"
	NpmPackageDisabledMode   NpmPackageMode = "disabled"
	NpmPackageReferencedMode NpmPackageMode = "referenced"
)

// ProtoMode controls how proto_library() targets are integrated with the JS/TS
// generation: whether a ts_proto_library() wrapper is generated, or whether
// proto_library() is consumed directly via a rules_js aspect.
type ProtoMode string

const (
	// ProtoModeEnabled: gazelle generates a ts_proto_library() wrapping each
	// proto_library() and resolves proto-generated import specs to that
	// wrapper. The default.
	ProtoModeEnabled ProtoMode = "enabled"
	// ProtoModeDisabled: no ts_proto_library() is generated and proto-generated
	// imports are not resolved.
	ProtoModeDisabled ProtoMode = "disabled"
	// ProtoModeAspect: no ts_proto_library() is generated; instead a rules_js
	// aspect on proto_library() produces the JS/TS outputs (see
	// https://github.com/aspect-build/rules_js/commit/a413051) so
	// js_library/ts_project can depend directly on a proto_library() target.
	// Gazelle resolves proto-generated import specs to the proto_library().
	ProtoModeAspect ProtoMode = "aspect"
)

const (
	DefaultNpmLinkAllTargetName = "node_modules"
	TargetNameDirectoryVar      = "{dirname}"
	DefaultLibraryName          = TargetNameDirectoryVar
	DefaultTestsName            = TargetNameDirectoryVar + "_tests"

	// The default name for ts_proto_library rules, where {proto_library} is the name of the proto target
	ProtoNameVar            = "{proto_library}"
	DefaultProtoLibraryName = ProtoNameVar + "_ts"

	// The suffix added to the end of a target being wrapped in a package.
	PackageSrcSuffix = "_lib"

	// TODO: the default should align with the rules_js default npm_translate_lock(npm_package_target_name)
	// See https://github.com/aspect-build/aspect-cli/issues/560
	DefaultNpmPackageTargetName = TargetNameDirectoryVar
)

type TargetGroup struct {
	// The target name template of the target group.
	// Supports {dirname} variable.
	name string

	// Glob patterns for sources, overriding any inherited patterns.
	customSources []string

	// Source glob patterns inherited from the parent package, shadowed by any locally specified customSources.
	// At the root the inherited values may be from the pre-configured DefaultSourceGlobs.
	inheritedSources []string

	// Glob patterns for assets, overriding any inherited patterns.
	customAssets []string

	// Asset glob patterns inherited from the parent package, shadowed by any locally specified customAssets.
	inheritedAssets []string

	// The `visibility` of the target
	visibility []label.Label

	// Imports declared via [Directive_Import] in this package and its ancestors, added to the target's
	// `deps` in addition to those parsed out of its sources.
	imports []declaredImport

	// If the targets are always testonly
	testonly bool
}

// The [Directive_Import] mode word resolving to the nearest provider at or above the importing package.
const importModeNearest = "nearest"

// declaredImport represents a [Directive_Import] entry
type declaredImport struct {
	// The import specifier as written in the directive.
	spec string

	// The symbol to resolve: a package name, a workspace-relative file path, or for a nearest
	// import a file path relative to each package tried.
	id string

	// Resolve to the nearest provider at or above the importing package.
	nearest bool
}

func boolPtr(b bool) *bool { return &b }

var DefaultSourceGlobs = []*TargetGroup{
	&TargetGroup{
		name:             DefaultLibraryName,
		customSources:    []string{},
		inheritedSources: []string{fmt.Sprintf("%s/**/*.{%s}", rootDirVar, strings.Join(defaultTypescriptFileExtensionsArray, ","))},
		testonly:         false,
	},
	&TargetGroup{
		name:             DefaultTestsName,
		customSources:    []string{},
		inheritedSources: []string{fmt.Sprintf("%s/**/*.{spec,test}.{%s}", rootDirVar, strings.Join(defaultTypescriptFileExtensionsArray, ","))},
		testonly:         true,
	},
}

var (
	rootDirVar = "${rootDir}"

	// Array of default typescript source file extensions
	defaultTypescriptFileExtensionsArray = []string{"ts", "tsx", "mts", "cts"}
)

// ValidationMode represents what should happen when validation errors are found.
type ValidationMode int

const (
	// ValidationError has gazelle produce an error when validation errors are found.
	ValidationError ValidationMode = iota
	// ValidationWarn has gazelle print warnings when validation errors are found.
	ValidationWarn
	// ValidationOff has gazelle swallow validation errors silently.
	ValidationOff
)

type PackageTargetKind string

const (
	PackageTargetKind_Package PackageTargetKind = NpmPackageKind
	PackageTargetKind_Library PackageTargetKind = JsLibraryKind
)

type jsResolve struct {
	importGlob common.GlobExpr
	label      *label.Label
}

// targetTsConfig holds per-target-group tsconfig settings.
type targetTsConfig struct {
	// Whether ts_config generation and attribute reflection is enabled.
	// When nil, inherits from the default group at read time.
	enabled *bool
	// The tsconfig filename (e.g. "tsconfig.json", "tsconfig.test.json").
	fileName string
	// ts_project attributes that should not be generated from the tsconfig.
	ignoredProps []string
}

// JsGazelleConfig represents a config extension for a specific Bazel package.
type JsGazelleConfig struct {
	rel    string
	parent *JsGazelleConfig

	generationEnabled bool

	packageTargetKind PackageTargetKind

	protoMode                ProtoMode
	packageGenerationEnabled NpmPackageMode

	pnpmLockRel  string
	pnpmLockDir  string
	pnpmLockPath string

	groupTsConfigs      map[string]*targetTsConfig
	tsConfigPackageDeps bool

	ignoreDependencies       []common.GlobExpr
	resolves                 []jsResolve
	validateImportStatements ValidationMode
	targets                  []*TargetGroup

	collectAssetImports bool
	collectAssetJsx     bool
	collectAssetURL     bool

	// Generated rule names
	npmLinkAllTargetName       string
	targetNamingOverrides      map[string]string
	npmPackageNamingConvention string
	tsProtoLibraryName         string
}

// New creates a new JsGazelleConfig.
func newRootConfig() *JsGazelleConfig {
	// Deep-copy DefaultSourceGlobs so per-package mutations (e.g. addTargetGlob)
	// don't leak into the package-level default and across gazelle invocations.
	targets := make([]*TargetGroup, len(DefaultSourceGlobs))
	for i, t := range DefaultSourceGlobs {
		cp := *t
		cp.customSources = append([]string{}, t.customSources...)
		cp.customAssets = append([]string{}, t.customAssets...)
		targets[i] = &cp
	}

	return &JsGazelleConfig{
		rel:                        "",
		generationEnabled:          true,
		protoMode:                  ProtoModeEnabled,
		packageGenerationEnabled:   NpmPackageReferencedMode,
		packageTargetKind:          PackageTargetKind_Package,
		pnpmLockRel:                "",
		pnpmLockDir:                "",
		pnpmLockPath:               "pnpm-lock.yaml",
		groupTsConfigs:             map[string]*targetTsConfig{"": {enabled: boolPtr(true), fileName: "tsconfig.json"}},
		tsConfigPackageDeps:        false,
		ignoreDependencies:         []common.GlobExpr{},
		resolves:                   []jsResolve{},
		validateImportStatements:   ValidationError,
		collectAssetImports:        true,
		collectAssetJsx:            true,
		collectAssetURL:            true,
		npmLinkAllTargetName:       DefaultNpmLinkAllTargetName,
		npmPackageNamingConvention: DefaultNpmPackageTargetName,
		targetNamingOverrides:      make(map[string]string),
		tsProtoLibraryName:         DefaultProtoLibraryName,
		targets:                    targets,
	}
}

// The effective source glob patterns for this group.
func (g *TargetGroup) sourceGlobs() []string {
	if len(g.customSources) > 0 {
		return g.customSources
	}
	return g.inheritedSources
}

// The effective asset glob patterns for this group.
func (g *TargetGroup) assetGlobs() []string {
	if len(g.customAssets) > 0 {
		return g.customAssets
	}
	return g.inheritedAssets
}

func (g *TargetGroup) newChild() *TargetGroup {
	return &TargetGroup{
		name:             g.name,
		customSources:    []string{},
		inheritedSources: g.sourceGlobs(),
		customAssets:     []string{},
		inheritedAssets:  g.assetGlobs(),
		imports:          slices.Clone(g.imports),
		testonly:         g.testonly,
		visibility:       g.visibility,
	}
}

// NewChild creates a new child JsGazelleConfig. It inherits desired values from the
// current JsGazelleConfig and sets itself as the parent to the child.
func (c *JsGazelleConfig) NewChild(childPath string) *JsGazelleConfig {
	cCopy := *c
	cCopy.rel = childPath
	cCopy.parent = c
	cCopy.ignoreDependencies = []common.GlobExpr{}
	cCopy.resolves = []jsResolve{}

	// Copy the targets, any modifications will be local.
	cCopy.targets = make([]*TargetGroup, 0, len(c.targets))
	for _, target := range c.targets {
		cCopy.targets = append(cCopy.targets, target.newChild())
	}

	// Copy the per-group tsconfig settings, any modifications will be local.
	cCopy.groupTsConfigs = make(map[string]*targetTsConfig, len(c.groupTsConfigs))
	for k, v := range c.groupTsConfigs {
		cp := *v
		cp.ignoredProps = append([]string{}, v.ignoredProps...)
		cCopy.groupTsConfigs[k] = &cp
	}

	// Copy the overrides, any modifications will be local.
	cCopy.targetNamingOverrides = make(map[string]string, len(c.targetNamingOverrides))
	for k, v := range c.targetNamingOverrides {
		cCopy.targetNamingOverrides[k] = v
	}

	return &cCopy
}

// Render a target name by applying target name tmeplate vars
func (c *JsGazelleConfig) renderTargetName(baseName, packageName string) string {
	return strings.ReplaceAll(baseName, TargetNameDirectoryVar, packageName)
}

func (c *JsGazelleConfig) SetVisibility(groupName string, visLabels []string) error {
	target := c.GetSourceTarget(groupName)
	if target == nil {
		return fmt.Errorf("Target %q not found in %q", groupName, c.rel)
	}

	target.visibility = make([]label.Label, 0, len(visLabels))

	for _, v := range visLabels {
		l, labelErr := label.Parse(strings.TrimSpace(v))
		if labelErr != nil {
			return fmt.Errorf("invalid label %q for visibility: %w", v, labelErr)
		}

		target.visibility = append(target.visibility, l)
	}

	return nil
}

// SetGenerationEnabled sets whether the extension is enabled or not.
func (c *JsGazelleConfig) SetGenerationEnabled(enabled bool) {
	c.generationEnabled = enabled
}

// GenerationEnabled returns whether the extension is enabled or not.
func (c *JsGazelleConfig) GenerationEnabled() bool {
	return c.generationEnabled
}

func (c *JsGazelleConfig) getOrCreateGroupTsConfig(groupName string) *targetTsConfig {
	if tc, ok := c.groupTsConfigs[groupName]; ok {
		return tc
	}
	tc := &targetTsConfig{}
	c.groupTsConfigs[groupName] = tc
	return tc
}

func (c *JsGazelleConfig) SetTsConfigGenerationEnabled(groupName string, enabled bool) {
	c.getOrCreateGroupTsConfig(groupName).enabled = boolPtr(enabled)
}

// If ts_config extension is enabled for the given group.
// Falls back to the default group if the group has no explicit setting.
func (c *JsGazelleConfig) GetTsConfigGenerationEnabled(groupName string) bool {
	if tc, ok := c.groupTsConfigs[groupName]; ok && tc.enabled != nil {
		return *tc.enabled
	}
	if def := c.groupTsConfigs[""]; def != nil && def.enabled != nil {
		return *def.enabled
	}
	return true
}

func (c *JsGazelleConfig) SetTsConfigPackageDepsEnabled(enabled bool) {
	c.tsConfigPackageDeps = enabled
}

func (c *JsGazelleConfig) GetTsConfigPackageDepsEnabled() bool {
	return c.tsConfigPackageDeps
}

// TsConfigGroupNames returns group names sorted; the default group ("") sorts first.
func (c *JsGazelleConfig) TsConfigGroupNames() []string {
	names := make([]string, 0, len(c.groupTsConfigs))
	for name := range c.groupTsConfigs {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (c *JsGazelleConfig) SetProtoMode(mode ProtoMode) {
	c.protoMode = mode
}

// If ts_proto_library() target generation is enabled.
func (c *JsGazelleConfig) ProtoTsTargetGenerationEnabled() bool {
	return c.generationEnabled && c.protoMode == ProtoModeEnabled
}

// If proto-generated imports should resolve directly to proto_library() targets
// (the rules_js aspect mode).
func (c *JsGazelleConfig) ProtoAspectEnabled() bool {
	return c.generationEnabled && c.protoMode == ProtoModeAspect
}

func (c *JsGazelleConfig) SetNpmPackageGenerationMode(mode NpmPackageMode) {
	c.packageGenerationEnabled = mode
}

func (c *JsGazelleConfig) GetNpmPackageGenerationMode() NpmPackageMode {
	return c.packageGenerationEnabled
}

// Set the pnpm-workspace.yaml file path.
func (c *JsGazelleConfig) SetPnpmLockfile(pnpmLockPath string) {
	// The path to the lockfile and what it is relative to
	c.pnpmLockRel = c.rel
	c.pnpmLockPath = path.Clean(pnpmLockPath)

	// The exact directory of the lockfile
	pnpmLockDir, _ := path.Split(path.Join(c.pnpmLockRel, c.pnpmLockPath))
	c.pnpmLockDir = strings.Trim(pnpmLockDir, "/")
}
func (c *JsGazelleConfig) PnpmLockDir() string {
	return c.pnpmLockDir
}

// Set the tsconfig.json file name
func (c *JsGazelleConfig) SetTsconfigFile(groupName, fileName string) {
	c.getOrCreateGroupTsConfig(groupName).fileName = path.Clean(fileName)
}

func (c *JsGazelleConfig) AddIgnoredTsConfig(groupName, propName string) {
	for _, prop := range tsProjectReflectedConfigAttributes {
		if prop == propName {
			tc := c.getOrCreateGroupTsConfig(groupName)
			tc.ignoredProps = append(tc.ignoredProps, propName)
			return
		}
	}

	fmt.Fprintf(os.Stderr, "Unknown ts_project attribute to ignore: %q\n\nIgnored attributes must be the ts_project attribute, not the tsconfig.json option name\n", propName)
}

func (c *JsGazelleConfig) IsTsConfigIgnored(groupName, propName string) bool {
	for _, key := range []string{"", groupName} {
		if tc, ok := c.groupTsConfigs[key]; ok && slices.Contains(tc.ignoredProps, propName) {
			return true
		}
	}
	return false
}

// Adds a dependency to the list of ignored dependencies for
// a given package. Adding an ignored dependency to a package also makes it
// ignored on a subpackage.
func (c *JsGazelleConfig) AddIgnoredImport(impGlob string) {
	ge, err := common.ParseGlobExpression(impGlob)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid js ignore import glob: %s\n", impGlob)
		return
	}

	c.ignoreDependencies = append(c.ignoreDependencies, ge)
}

// Checks if a import is ignored in the given package or
// in one of the parent packages up to the workspace root.
func (c *JsGazelleConfig) IsImportIgnored(impt string) bool {
	config := c
	for config != nil {
		for _, glob := range config.ignoreDependencies {
			if glob(impt) {
				return true
			}
		}

		config = config.parent
	}

	return false
}

func (c *JsGazelleConfig) AddResolve(imprt string, label *label.Label) {
	expr, err := common.ParseGlobExpression(imprt)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid js resolve glob: %s\n", imprt)
		return
	}

	c.resolves = append(c.resolves, jsResolve{importGlob: expr, label: label})
}

func (c *JsGazelleConfig) GetResolution(imprt string) *label.Label {
	config := c
	for config != nil {
		for _, resolve := range config.resolves {
			if resolve.importGlob(imprt) {
				return resolve.label
			}
		}
		config = config.parent
	}

	return nil
}

// SetValidateImportStatements sets the ValidationMode for TypeScript import
// statements. It throws an error if this is set multiple times, i.e. if the
// directive is specified multiple times in the Bazel workspace.
func (c *JsGazelleConfig) SetValidateImportStatements(mode ValidationMode) {
	c.validateImportStatements = mode
}

// ValidateImportStatements returns whether the TypeScript import statements should
// be validated or not. If this option was not explicitly specified by the user,
// it defaults to true.
func (c *JsGazelleConfig) ValidateImportStatements() ValidationMode {
	return c.validateImportStatements
}

func (c *JsGazelleConfig) SetCollectAssetsFrom(kinds ...ImportKind) {
	c.collectAssetImports = false
	c.collectAssetJsx = false
	c.collectAssetURL = false
	for _, kind := range kinds {
		switch kind {
		case ImportKindImport:
			c.collectAssetImports = true
		case ImportKindJsx:
			c.collectAssetJsx = true
		case ImportKindURL:
			c.collectAssetURL = true
		}
	}
}

func (c *JsGazelleConfig) CollectAssetsFrom(kind ImportKind) bool {
	switch kind {
	case ImportKindImport:
		return c.collectAssetImports
	case ImportKindJsx:
		return c.collectAssetJsx
	case ImportKindURL:
		return c.collectAssetURL
	default:
		return true
	}
}

// SetLibraryNamingConvention sets the ts_project target naming convention.
func (c *JsGazelleConfig) SetLibraryNamingConvention(libraryNamingConvention string) {
	c.targetNamingOverrides[DefaultLibraryName] = libraryNamingConvention
}

// SetTestsNamingLibraryConvention sets the ts_project test target naming convention.
func (c *JsGazelleConfig) SetTestsNamingLibraryConvention(testsNamingConvention string) {
	c.targetNamingOverrides[DefaultTestsName] = testsNamingConvention
}

func (c *JsGazelleConfig) ReverseMapTargetName(mappedName string) string {
	for name, override := range c.targetNamingOverrides {
		if override == mappedName {
			return name
		}
	}
	return mappedName
}

// parseGroupGlob splits a "[group] glob" directive value into the target group
// name and glob pattern, defaulting to defaultGroup when no group is specified.
func (c *JsGazelleConfig) parseGroupGlob(value, defaultGroup string) (group, glob string) {
	group, glob = defaultGroup, value

	if before, after, found := strings.Cut(value, " "); found {
		group = c.ReverseMapTargetName(before)
		glob = strings.TrimSpace(after)
	}

	return group, glob
}

func (c *JsGazelleConfig) MapTargetName(name string) string {
	if n := c.targetNamingOverrides[name]; n != "" {
		return n
	}
	return name
}

func (c *JsGazelleConfig) SetNpmPackageNamingConvention(testsNamingConvention string) {
	c.npmPackageNamingConvention = testsNamingConvention
}

func (c *JsGazelleConfig) RenderNpmPackageTargetName(packageName string) string {
	return c.renderTargetName(c.npmPackageNamingConvention, packageName)
}

func (c *JsGazelleConfig) SetTsProtoLibraryNamingConvention(tsProtoLibraryName string) {
	c.tsProtoLibraryName = tsProtoLibraryName
}

func (c *JsGazelleConfig) RenderTsProtoLibraryName(protoLibraryName string) string {
	return strings.ReplaceAll(c.tsProtoLibraryName, ProtoNameVar, protoLibraryName)
}

func (c *JsGazelleConfig) RenderTsConfigName(tsconfigName string) string {
	return strings.ReplaceAll(strings.TrimSuffix(path.Base(tsconfigName), ".json"), ".", "_")
}

// Returns the ts_project target name by performing all substitutions.
func (c *JsGazelleConfig) RenderSourceTargetName(groupName, packageName string, hasPackageTarget bool) string {
	mappedGroupName := c.MapTargetName(groupName)
	ruleName := c.renderTargetName(mappedGroupName, packageName)

	// If rendering the default library and both the library and npm_package
	// names still have the default configuration then the npm_package takes
	// that default name. The library name then gets the "npm source library"
	// target name.
	if hasPackageTarget && groupName == DefaultLibraryName && mappedGroupName == DefaultLibraryName {
		npmPackageRuleName := c.RenderNpmPackageTargetName(packageName)
		if ruleName == npmPackageRuleName {
			return ruleName + PackageSrcSuffix
		}
	}

	return ruleName
}

// Return a list of all source groups for this config, including primary library + tests.
// The list is the source of truth for the order of groups
func (c *JsGazelleConfig) GetSourceTargets() []*TargetGroup {
	return c.targets
}
func (c *JsGazelleConfig) GetSourceTarget(targetName string) *TargetGroup {
	// Update existing target with the same name
	for _, target := range c.targets {
		if target.name == targetName {
			return target
		}
	}

	return nil
}

// AddTargetImport declares an import on the targetName group's target, in addition to those
// inherited from ancestor packages. Declaring a symbol again replaces its earlier entry, so a
// sub-package can change its mode. See [declaredImport].
func (c *JsGazelleConfig) AddTargetImport(targetName string, imp declaredImport) error {
	if imp.id == "" {
		return fmt.Errorf("missing symbol to import")
	}

	target := c.GetSourceTarget(targetName)
	if target == nil {
		return fmt.Errorf("Target %q not found in %q", targetName, c.rel)
	}

	if i := slices.IndexFunc(target.imports, func(d declaredImport) bool { return d.id == imp.id }); i >= 0 {
		target.imports[i] = imp
	} else {
		target.imports = append(target.imports, imp)
	}

	return nil
}

// Trims any leading "./", validates the glob.
// The adjective (e.g. "asset ") is interpolated into the error message.
func normalizeAndValidateGlob(targetName, adjective, glob string) (string, error) {
	glob = strings.TrimPrefix(glob, "./")

	if _, err := common.ParseGlobExpression(glob); err != nil {
		return "", fmt.Errorf("Invalid target (%s) %sglob %q: %w", targetName, adjective, glob, err)
	}

	return glob, nil
}

// AddTargetGlob sets the glob used to find source files for the specified target
func (c *JsGazelleConfig) addTargetGlob(targetName, glob string, isTestOnly bool) error {
	glob, err := normalizeAndValidateGlob(targetName, "", glob)
	if err != nil {
		return err
	}

	// Update existing target with the same name
	for _, target := range c.targets {
		if target.name == targetName {
			if target.testonly != isTestOnly {
				targetWord := "non-test"
				overrideWord := "test"
				if target.testonly {
					targetWord = "test"
					overrideWord = "non-test"
				}
				return fmt.Errorf("Custom %s target %s:%s can not override %s target", targetWord, c.rel, targetName, overrideWord)
			}

			target.customSources = append(target.customSources, glob)
			return nil
		}
	}

	// ... otherwise create a new target
	c.targets = append(c.targets, &TargetGroup{
		name:          targetName,
		customSources: []string{glob},
		testonly:      isTestOnly,
	})
	return nil
}

// addTargetAssetGlob adds a glob collecting additional asset files for the
// specified target, in addition to assets detected within parsed source files.
func (c *JsGazelleConfig) addTargetAssetGlob(targetName, glob string) error {
	glob, err := normalizeAndValidateGlob(targetName, "asset ", glob)
	if err != nil {
		return err
	}

	if glob == "" {
		return fmt.Errorf("Empty asset glob for target (%s)", targetName)
	}

	target := c.GetSourceTarget(targetName)
	if target == nil {
		return fmt.Errorf("Target %q not found in %q", targetName, c.rel)
	}

	target.customAssets = append(target.customAssets, glob)
	return nil
}
