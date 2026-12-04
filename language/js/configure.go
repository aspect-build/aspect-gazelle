package gazelle

import (
	"flag"
	"fmt"
	"os"
	"path"
	"strings"

	common "github.com/aspect-build/aspect-gazelle/common"
	BazelLog "github.com/aspect-build/aspect-gazelle/common/logger"
	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/label"
	"github.com/bazelbuild/bazel-gazelle/rule"
)

// Configurer satisfies the config.Configurer interface. It's the
// language-specific configuration extension.
var _ config.Configurer = (*typeScriptLang)(nil)

// RegisterFlags registers command-line flags used by the extension. This
// method is called once with the root configuration when Gazelle
// starts. RegisterFlags may set an initial values in Config.Exts. When flags
// are set, they should modify these values.
func (ts *typeScriptLang) RegisterFlags(fs *flag.FlagSet, cmd string, c *config.Config) {
}

// CheckFlags validates the configuration after command line flags are parsed.
// This is called once with the root configuration when Gazelle starts.
// CheckFlags may set default values in flags or make implied changes.
func (ts *typeScriptLang) CheckFlags(fs *flag.FlagSet, c *config.Config) error {
	return nil
}

// KnownDirectives returns a list of directive keys that this Configurer can
// interpret. Gazelle prints errors for directives that are not recoginized by
// any Configurer.
func (ts *typeScriptLang) KnownDirectives() []string {
	return []string{
		Directive_TypeScriptExtension,
		Directive_TypeScriptProtoExtension,
		Directive_TypeScriptConfigExtension,
		Directive_NpmPackageExtension,
		Directive_Visibility,
		Directive_Lockfile,
		Directive_TsconfigFile,
		Directive_TypeScriptConfigIgnore,
		Directive_TsConfigPackageDeps,
		Directive_IgnoreImports,
		Directive_Resolve,
		Directive_ValidateImportStatements,
		Directive_LibraryNamingConvention,
		Directive_TestsNamingConvention,
		Directive_NpmPackageNameConvention,
		Directive_ProtoNamingConvention,
		Directive_PackageRuleKind,
		Directive_LibraryFiles,
		Directive_TestFiles,
		Directive_Assets,
		Directive_AssetFiles,
		Directive_Import,

		// TODO(deprecated): remove
		Directive_CustomTargetFiles,
		Directive_CustomTargetTestFiles,
		Directive_JsGenerationMode,
	}
}

// Configure modifies the configuration using directives and other information
// extracted from a build file. Configure is called in each directory.
//
// c is the configuration for the current directory. It starts out as a copy
// of the configuration for the parent directory.
//
// rel is the slash-separated relative path from the repository root to
// the current directory. It is "" for the root directory itself.
//
// f is the build file for the current directory or nil if there is no
// existing build file.
func (ts *typeScriptLang) Configure(c *config.Config, rel string, f *rule.File) {
	BazelLog.Tracef("Configure(%s): %s", LanguageName, rel)

	// Create the root config.
	if cfg, exists := c.Exts[LanguageName]; !exists {
		c.Exts[LanguageName] = newRootConfig()
	} else {
		c.Exts[LanguageName] = cfg.(*JsGazelleConfig).NewChild(rel)
	}

	if f != nil {
		ts.readDirectives(c, rel, f)
	}

	ts.readConfigurations(c, rel)
}

func (ts *typeScriptLang) readConfigurations(c *config.Config, rel string) {
	config := c.Exts[LanguageName].(*JsGazelleConfig)

	// pnpm
	if rel == config.pnpmLockRel {
		if common.WalkHasPath(config.pnpmLockRel, config.pnpmLockPath) {
			ts.addPnpmLockfile(c, config, path.Join(config.pnpmLockRel, config.pnpmLockPath))
		}
	}

	// tsconfig
	for groupName, tc := range config.groupTsConfigs {
		if tc.fileName != "" && common.WalkHasPath(rel, tc.fileName) {
			ts.tsconfig.SetTsConfigFile(c.RepoRoot, rel, groupName, tc.fileName)
		}
	}

	// packages - pnpm or arbitrary package.json files
	if common.WalkHasPath(rel, NpmPackageFilename) {
		ts.packageJsonDirs[rel] = struct{}{}
	}
}

func (ts *typeScriptLang) readDirectives(c *config.Config, rel string, f *rule.File) {
	config := c.Exts[LanguageName].(*JsGazelleConfig)

	for _, d := range f.Directives {
		value := strings.TrimSpace(d.Value)

		switch d.Key {
		case Directive_TypeScriptExtension:
			config.SetGenerationEnabled(common.ReadEnabled(d))
		case Directive_TypeScriptConfigExtension:
			groupName, groupValue, hasGroup := strings.Cut(value, " ")
			if !hasGroup {
				groupValue = groupName
				groupName = ""
			} else {
				groupName = config.ReverseMapTargetName(groupName)
			}
			config.SetTsConfigGenerationEnabled(groupName, strings.TrimSpace(groupValue) == "enabled")
		case Directive_TypeScriptProtoExtension:
			switch value {
			case string(ProtoModeEnabled):
				config.SetProtoMode(ProtoModeEnabled)
			case string(ProtoModeDisabled):
				config.SetProtoMode(ProtoModeDisabled)
			case string(ProtoModeAspect):
				config.SetProtoMode(ProtoModeAspect)
			default:
				BazelLog.Fatalf("Invalid %s value: %q (expected enabled, disabled, or aspect)", Directive_TypeScriptProtoExtension, d.Value)
			}
		case Directive_NpmPackageExtension:
			if strings.TrimSpace(d.Value) == string(NpmPackageReferencedMode) {
				config.SetNpmPackageGenerationMode(NpmPackageReferencedMode)
			} else if common.ReadEnabled(d) {
				config.SetNpmPackageGenerationMode(NpmPackageEnabledMode)
			} else {
				config.SetNpmPackageGenerationMode(NpmPackageDisabledMode)
			}
		case Directive_Visibility:
			group := DefaultLibraryName

			// A list of all non-empty labels
			visLabels := make([]string, 0, 1)
			for visLabel := range strings.SplitSeq(value, " ") {
				if trimmedVisLabel := strings.TrimSpace(visLabel); trimmedVisLabel != "" {
					visLabels = append(visLabels, trimmedVisLabel)
				}
			}

			// The first entry may be the group-key, not a label
			if len(visLabels) > 0 && !(strings.HasPrefix(visLabels[0], ":") || strings.HasPrefix(visLabels[0], "//")) {
				group = config.ReverseMapTargetName(visLabels[0])
				visLabels = visLabels[1:]
			}

			err := config.SetVisibility(group, visLabels)
			if err != nil {
				common.MisconfiguredErrorf(c, "Invalid %s: %v", Directive_Visibility, err)
				return
			}

		case Directive_Lockfile:
			config.SetPnpmLockfile(value)
		case Directive_TsconfigFile:
			groupName, groupFile, hasGroup := strings.Cut(value, " ")
			if !hasGroup {
				groupFile = groupName
				groupName = ""
			} else {
				groupName = config.ReverseMapTargetName(groupName)
			}
			config.SetTsconfigFile(groupName, strings.TrimSpace(groupFile))
		case Directive_TypeScriptConfigIgnore:
			// TODO: potentially support multiple comma-separated properties, removing properties instead of only adding
			groupName, propName, hasGroup := strings.Cut(value, " ")
			if !hasGroup {
				propName = groupName
				groupName = ""
			} else {
				groupName = config.ReverseMapTargetName(groupName)
			}
			config.AddIgnoredTsConfig(groupName, strings.TrimSpace(propName))
		case Directive_TsConfigPackageDeps:
			config.SetTsConfigPackageDepsEnabled(common.ReadEnabled(d))
		case Directive_IgnoreImports:
			config.AddIgnoredImport(strings.TrimSpace(value))
		case Directive_Resolve:
			globTarget := strings.Split(value, " ")
			if len(globTarget) != 2 {
				common.MisconfiguredErrorf(c, "invalid value for directive %q: %s: value must be filename/glob + label",
					Directive_Resolve, d.Value)
				return
			}

			label, labelErr := label.Parse(strings.TrimSpace(globTarget[1]))
			if labelErr != nil {
				common.MisconfiguredErrorf(c, "invalid label for directive %q: %s - %v",
					Directive_Resolve, label, labelErr)
				return
			}

			config.AddResolve(strings.TrimSpace(globTarget[0]), &label)
		case Directive_ValidateImportStatements:
			switch value {
			case "error":
				config.SetValidateImportStatements(ValidationError)
			case "warn":
				config.SetValidateImportStatements(ValidationWarn)
			case "off":
				config.SetValidateImportStatements(ValidationOff)
			default:
				common.MisconfiguredErrorf(c, "invalid value for directive %q: %s", Directive_ValidateImportStatements, d.Value)
				return
			}
		case Directive_ProtoNamingConvention:
			config.SetTsProtoLibraryNamingConvention(value)
		case Directive_LibraryNamingConvention:
			config.SetLibraryNamingConvention(value)
		case Directive_TestsNamingConvention:
			config.SetTestsNamingLibraryConvention(value)
		case Directive_NpmPackageNameConvention:
			config.SetNpmPackageNamingConvention(value)
		case Directive_PackageRuleKind:
			switch value {
			case JsLibraryKind:
				config.packageTargetKind = JsLibraryKind
			case NpmPackageKind:
				config.packageTargetKind = NpmPackageKind
			default:
				common.MisconfiguredErrorf(c, "invalid value for directive %q: %s", Directive_PackageRuleKind, d.Value)
				return
			}
		case Directive_LibraryFiles:
			group, groupGlob := config.parseGroupGlob(value, DefaultLibraryName)

			if err := config.addTargetGlob(group, groupGlob, false); err != nil {
				common.MisconfiguredErrorf(c, "directive %q: %s", Directive_LibraryFiles, err)
				return
			}
		case Directive_TestFiles:
			group, groupGlob := config.parseGroupGlob(value, DefaultTestsName)

			if err := config.addTargetGlob(group, groupGlob, true); err != nil {
				common.MisconfiguredErrorf(c, "directive %q: %s", Directive_TestFiles, err)
				return
			}
		case Directive_AssetFiles:
			group, groupGlob := config.parseGroupGlob(value, DefaultLibraryName)

			if err := config.addTargetAssetGlob(group, groupGlob); err != nil {
				common.MisconfiguredErrorf(c, "directive %q: %s", Directive_AssetFiles, err)
				return
			}
		case Directive_Import:
			group, imp, err := config.parseImportDirective(value)
			if err != nil {
				common.MisconfiguredErrorf(c, "invalid value for directive %q: %s: %v", Directive_Import, d.Value, err)
				return
			}

			if err := config.AddTargetImport(group, imp); err != nil {
				common.MisconfiguredErrorf(c, "directive %q: %s", Directive_Import, err)
				return
			}
		case Directive_Assets:
			if value == "" {
				common.MisconfiguredErrorf(c, "invalid value for directive %q: %s", Directive_Assets, d.Value)
				return
			}

			assetKinds := make([]ImportKind, 0, 3)
			for _, token := range strings.Fields(value) {
				for _, part := range strings.Split(token, ",") {
					assetType := strings.TrimSpace(part)
					if assetType == "" {
						continue
					}

					switch assetType {
					case string(ImportKindImport):
						assetKinds = append(assetKinds, ImportKindImport)
					case string(ImportKindJsx):
						assetKinds = append(assetKinds, ImportKindJsx)
					case string(ImportKindURL):
						assetKinds = append(assetKinds, ImportKindURL)
					default:
						common.MisconfiguredErrorf(c, "invalid value for directive %q: %s", Directive_Assets, d.Value)
						return
					}
				}
			}

			// Overwrite any inherited configuration for asset collection.
			config.SetCollectAssetsFrom(assetKinds...)

		// TODO: remove, deprecated
		case Directive_CustomTargetFiles:
			fmt.Fprintf(os.Stderr, "DEPRECATED: %s is deprecated, use %s\n", Directive_CustomTargetFiles, Directive_LibraryFiles)
			os.Exit(1)
		case Directive_CustomTargetTestFiles:
			fmt.Fprintf(os.Stderr, "DEPRECATED: %s is deprecated, use %s\n", Directive_CustomTargetTestFiles, Directive_TestFiles)
			os.Exit(1)
		case Directive_JsGenerationMode:
			fmt.Fprintf(os.Stderr, "DEPRECATED: %s is deprecated, use standard gazelle generation_mode update_only|create_and_update\n", Directive_JsGenerationMode)
			os.Exit(1)
		}
	}
}

// parseImportDirective parses a [Directive_Import] value into its optional target group and
// the import it declares:
//
//	# gazelle:js_import [target_group] <specifier> [nearest]
//
// A trailing "nearest" is always read as the mode word, so a package named "nearest" cannot
// be declared.
func (c *JsGazelleConfig) parseImportDirective(value string) (string, declaredImport, error) {
	var imp declaredImport

	fields := strings.Fields(value)
	if len(fields) > 0 && fields[len(fields)-1] == importModeNearest {
		imp.nearest = true
		fields = fields[:len(fields)-1]
	}

	group := DefaultLibraryName
	switch len(fields) {
	case 0:
		return "", imp, fmt.Errorf("missing specifier to import")
	case 1:
		imp.spec = fields[0]
	case 2:
		group = c.ReverseMapTargetName(fields[0])
		imp.spec = fields[1]
	default:
		return "", imp, fmt.Errorf("expected an optional target name, a specifier, and an optional %q", importModeNearest)
	}

	id, err := c.declaredImportId(imp.spec, imp.nearest)
	if err != nil {
		return "", imp, err
	}
	imp.id = id

	return group, imp, nil
}

// declaredImportId returns the symbol a [Directive_Import] specifier resolves to. It follows JS
// import semantics, with the declaring package standing in for the importing file: a "./" or
// "../" specifier is a file relative to the declaring package, and a bare specifier is a package.
// A nearest import's file is relative to each directory the walk tries instead, so it must be a
// relative specifier naming a file within each directory the walk tries.
func (c *JsGazelleConfig) declaredImportId(spec string, nearest bool) (string, error) {
	if strings.HasPrefix(spec, "/") {
		return "", fmt.Errorf("%q is an absolute path; use a relative path such as \".%s\"", spec, spec)
	}

	if !isRelativeSpecifier(spec) {
		if nearest {
			return "", fmt.Errorf("%q is a package; %q needs a relative path such as \"./%s\"", spec, importModeNearest, spec)
		}
		return spec, nil
	}

	base := c.rel
	if nearest {
		base = ""
	}

	id := path.Join(base, spec)
	if id == "." || id == ".." || strings.HasPrefix(id, "../") {
		if nearest {
			return "", fmt.Errorf("%q must name a file within each directory to be imported with %q", spec, importModeNearest)
		}
		return "", fmt.Errorf("%q from %q does not name a file in the workspace", spec, c.rel)
	}

	return id, nil
}

// isRelativeSpecifier reports whether spec is a relative JS import specifier rather than a bare one.
func isRelativeSpecifier(spec string) bool {
	return spec == "." || spec == ".." || strings.HasPrefix(spec, "./") || strings.HasPrefix(spec, "../")
}
