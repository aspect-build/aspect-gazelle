/*
 * Copyright 2022 Aspect Build Systems, Inc.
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

package typescript

import (
	"bytes"
	"path"
	"reflect"
	"testing"
)

func assertTrue(t *testing.T, b bool, msg string) {
	if !b {
		t.Error(msg)
	}
}

func assertEqual(t *testing.T, a, b string, msg string) {
	assertTrue(t, a == b, msg+"\n\tactual:   "+a+"\n\texpected: "+b)
}

func parseTest(t *testing.T, configDir, tsconfigJSON string) *TsConfig {
	options, err := parseTsConfigJSON(make(map[string]*TsConfig), identityResolver, ".", path.Join(configDir, "tsconfig.json"), bytes.NewReader([]byte(tsconfigJSON)))
	if err != nil {
		t.Fatalf("failed to parse options: %v\n\n%s", err, tsconfigJSON)
	}

	return options
}

func assertExpand(t *testing.T, options *TsConfig, p string, expected ...string) {
	assertExpandFrom(t, options, ".", p, expected...)
}

func assertExpandFrom(t *testing.T, options *TsConfig, from, p string, expected ...string) {
	actual := options.ExpandPaths(from, p)

	// TODO: why does reflect.DeepEqual not handle this case?
	if len(actual) == 0 && len(expected) == 0 {
		return
	}

	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("TsConfig ExpandPath(%q, %q):\n\texpected: %v\n\tactual:   %v", from, p, expected, actual)
	}
}

func TestIsRelativePath(t *testing.T) {
	t.Run("config metadata", func(t *testing.T) {
		subdirOptions := parseTest(t, "sub/dir", "{}")
		assertEqual(t, subdirOptions.ConfigDir, "sub/dir", "ConfigDir")
		assertEqual(t, subdirOptions.ConfigName, "tsconfig.json", "ConfigDir")
	})

	t.Run("relative path strings", func(t *testing.T) {

		shouldNotMatch := []string{
			"example/test",
			"/absolute/path",
			"another/not/relative/path",
			".dotfile",
		}

		for _, s := range shouldNotMatch {
			if isRelativePath(s) {
				t.Errorf("isRelativePath(%s) should not be relative but was matched as it would", s)
			}
		}

	})

	t.Run("not relative path strings", func(t *testing.T) {
		shouldMatch := []string{
			"./path",
			"../parent",
			".",
			"..",
		}

		for _, s := range shouldMatch {
			if !isRelativePath(s) {
				t.Errorf("isRelativePath(%s) should be relative but was NOT matched as it would", s)
			}
		}
	})

}

var _ TsConfigResolver = identityResolver

func identityResolver(dir, conf string) []string {
	return []string{path.Join(dir, conf)}
}

var _ TsConfigResolver = fooResolver

func fooResolver(dir, conf string) []string {
	return []string{
		path.Join(dir, conf),
		path.Join(dir, "./base.tsconfig.json"),
	}
}

func TestTsconfigLoad(t *testing.T) {
	t.Run("parse a tsconfig extending other", func(t *testing.T) {
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		if !extender.ImportHelpers {
			t.Errorf("should inherit compilerOptions.importHelpers")
		}
		assertEqual(t, extender.Paths.Rel, "src", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Paths.Map["alias-a"][0], "src/lib/a", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Extends[0], "./base.tsconfig.json", "should not fail extending")
	})

	t.Run("inherits baseUrl from extended config", func(t *testing.T) {
		// base.tsconfig.json sets `baseUrl: "src"`; this child omits it. Per tsc,
		// baseUrl is inherited across `extends` ("the configuration from the base
		// file are loaded first, then overridden by those in the inheriting
		// config file"). The resolver currently resets it to "." instead.
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, extender.BaseUrl, "src", "should inherit baseUrl from extended config")
	})

	t.Run("does not inherit baseUrl from base config containing no baseUrl", func(t *testing.T) {
		// empty.tsconfig.json does not set `baseUrl` so the child should not inherit any `baseUrl`.
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/subdir/extends-empty.tsconfig.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, extender.BaseUrl, ".", "should not inherit baseUrl from empty base config")
	})

	t.Run("inherits baseUrl re-anchored to the base's directory", func(t *testing.T) {
		// This child lives in subdir/ and extends ../base.tsconfig.json, which
		// sets `baseUrl: "src"`. Per tsc, relative paths "are resolved relative to
		// the configuration file they originated in", so from the child's dir the
		// inherited baseUrl is "../src" — matching how the inherited Paths.Rel
		// already resolves (see the sibling test above).
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/subdir/extends-base.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, extender.Paths.Rel, "../src", "sanity: inherited Paths.Rel is re-anchored to the base dir")
		assertEqual(t, extender.BaseUrl, "../src", "inherited baseUrl must be re-anchored to the base dir, like Paths.Rel")
	})

	t.Run("parse a tsconfig extending other in parent dir", func(t *testing.T) {
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/subdir/extends-base.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		if !extender.ImportHelpers {
			t.Errorf("should inherit compilerOptions.importHelpers")
		}
		assertEqual(t, extender.Paths.Rel, "../src", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Paths.Map["alias-a"][0], "src/lib/a", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Extends[0], "../base.tsconfig.json", "should not fail extending")
	})

	t.Run("parse a tsconfig extending other in parent dir and overriding paths", func(t *testing.T) {
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/subdir/extends-base-paths.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		if !extender.ImportHelpers {
			t.Errorf("should inherit compilerOptions.importHelpers")
		}
		// The child declares its own `paths` but no baseUrl, so per tsc its path
		// mappings resolve against the inherited baseUrl ("src" from the base),
		// re-anchored from this subdir to "../src" — not the child's own dir.
		assertEqual(t, extender.Paths.Rel, "../src", "child paths resolve against the inherited baseUrl")
		_, aliasAExists := extender.Paths.Map["alias-a"]
		assertTrue(t, !aliasAExists, "should override Paths from extended")
		assertEqual(t, extender.Paths.Map["alias-b"][0], "src/lib/b", "should override Paths.Map")
		assertEqual(t, extender.Extends[0], "../base.tsconfig.json", "should not fail extending")
	})

	t.Run("empty paths object overrides base paths", func(t *testing.T) {
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-paths-empty.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		_, aliasAExists := extender.Paths.Map["alias-a"]
		assertTrue(t, !aliasAExists, "paths: {} should override and clear base paths map")
	})

	t.Run("parse a tsconfig file extending itself", func(t *testing.T) {
		recursive, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-recursive.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, recursive.Extends[0], "./extends-recursive.json", "should not fail extending itself")
	})

	t.Run("parse a tsconfig file extending an unknown file", func(t *testing.T) {
		notFound, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-404.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, notFound.Extends[0], "./does-not-exist.json", "should not fail extending unknown")
	})

	t.Run("parse a tsconfig file extending a blank string", func(t *testing.T) {
		extendsBlank, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-empty.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertTrue(t, len(extendsBlank.Extends) == 0, "should not fail extending an empty str")
	})

	t.Run("parse example tsconfig file with comments, trialing commas", func(t *testing.T) {
		// See https://github.com/msolo/jsonr/issues/1#event-10736439202
		unknown, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/sourcegraph-svelt.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, unknown.Extends[0], "./.svelte-kit/tsconfig.json", "should preserve Extends value when present")
	})

	t.Run("parse a tsconfig file extending a named-import", func(t *testing.T) {
		extender, err := parseTsConfigJSONFile(make(map[string]*TsConfig), fooResolver, ".", "tests/extends-foo.json")
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, extender.Paths.Rel, "src", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Paths.Map["alias-a"][0], "src/lib/a", "should inherit Paths.Rel from extended")
		assertEqual(t, extender.Extends[0], "foo", "should not fail extending")
	})

	t.Run("parse a tsconfig extending multiple configs", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(
			make(map[string]*TsConfig),
			identityResolver,
			".",
			"tests/extends-multi.json",
		)
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertTrue(t, len(config.Extends) == 2, "expected 2 extends")
		assertEqual(t, config.Extends[0], "./multi-base-1.json", "first extends")
		assertEqual(t, config.Extends[1], "./multi-base-2.json", "second extends")

		if config.ImportHelpers {
			t.Errorf("expected ImportHelpers=false from base-2, got %v", config.ImportHelpers)
		}
		if config.SourceMap == nil || !*config.SourceMap {
			t.Errorf("expected SourceMap=true from base-2")
		}
		if config.Declaration == nil || !*config.Declaration {
			t.Errorf("expected Declaration=true inherited from base-1")
		}

		assertEqual(t, config.Paths.Rel, "lib2", "Paths.Rel should come from base-2")
		_, alias1Exists := config.Paths.Map["alias-1"]
		assertTrue(t, !alias1Exists, "alias-1 from base-1 should be overridden")
		assertEqual(t, config.Paths.Map["alias-2"][0], "src/2", "alias-2 from base-2 should exist")
	})

	t.Run("extends array order matters: reversed order flips overridden fields", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(
			make(map[string]*TsConfig),
			identityResolver,
			".",
			"tests/extends-multi-reversed.json",
		)
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		assertEqual(t, config.Extends[0], "./multi-base-2.json", "first extends")
		assertEqual(t, config.Extends[1], "./multi-base-1.json", "second extends")

		if !config.ImportHelpers {
			t.Errorf("expected ImportHelpers=true from base-1 (now right), got %v", config.ImportHelpers)
		}
		if config.Declaration == nil || !*config.Declaration {
			t.Errorf("expected Declaration=true from base-1")
		}
		if config.SourceMap == nil || !*config.SourceMap {
			t.Errorf("expected SourceMap=true from base-2")
		}

		assertEqual(t, config.Paths.Rel, "lib1", "Paths.Rel should come from base-1 (now right)")
		assertEqual(t, config.Paths.Map["alias-1"][0], "src/1", "alias-1 from base-1 should exist")
		_, alias2Exists := config.Paths.Map["alias-2"]
		assertTrue(t, !alias2Exists, "alias-2 from base-2 should be overridden")
	})

	t.Run("backward compatibility: single string extends", func(t *testing.T) {
		// This test verifies existing behavior still works
		extender, err := parseTsConfigJSONFile(
			make(map[string]*TsConfig),
			identityResolver,
			".",
			"tests/extends-base.json",
		)
		if err != nil {
			t.Errorf("parseTsConfigJSONFile: %v", err)
		}

		// Single string should result in single-element array
		assertEqual(t, extender.Extends[0], "./base.tsconfig.json", "should not fail extending")

		// Verify inherited values still work
		if !extender.ImportHelpers {
			t.Errorf("should inherit compilerOptions.importHelpers")
		}
	})
}

func TestTsBuildInfoFileConfigDirExpansion(t *testing.T) {
	t.Run("expand configDir in tsBuildInfoFile", func(t *testing.T) {
		options := parseTest(t, "pkg", `{
			"compilerOptions": {
				"baseUrl": "${configDir}/lib",
				"declarationDir": "${configDir}/types",
				"incremental": true,
				"outDir": "${configDir}/dist",
				"rootDir": "${configDir}/src",
				"tsBuildInfoFile": "${configDir}/lib-types/.tsbuildinfo"
			}
		}`)

		assertEqual(t, options.BaseUrl, "lib", "baseUrl should expand configDir")
		assertEqual(t, *options.DeclarationDir, "types", "declarationDir should expand configDir")
		assertEqual(t, options.OutDir, "dist", "outDir should expand configDir")
		assertEqual(t, options.RootDir, "src", "rootDir should expand configDir")
		assertEqual(t, options.TsBuildInfoFile, "lib-types/.tsbuildinfo", "tsBuildInfoFile should expand configDir")
	})
}

func TestTsconfigParse(t *testing.T) {
	t.Run("parse a tsconfig with empty config", func(t *testing.T) {
		options := parseTest(t, ".", "{}")

		if options.RootDir != "." {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, ".")
		}
	})

	t.Run("parse a tsconfig with empty compilerOptions", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {}}`)

		if options.RootDir != "." {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, ".")
		}
	})

	t.Run("parse a tsconfig with rootDir ''", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": ""}}`)

		if options.RootDir != "." {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, ".")
		}
	})

	t.Run("parse a tsconfig with rootDir '.'", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "."}}`)

		if options.RootDir != "." {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, ".")
		}
	})

	t.Run("parse a tsconfig with rootDir './'", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "./"}}`)

		if options.RootDir != "." {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, ".")
		}
	})

	t.Run("parse a tsconfig with rootDir", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "src"}}`)

		if options.RootDir != "src" {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, "src")
		}
	})

	t.Run("parse a tsconfig with rootDir/", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "src/"}}`)

		if options.RootDir != "src" {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, "src")
		}
	})

	t.Run("parse a tsconfig with ./rootDir relative", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "./src"}}`)

		if options.RootDir != "src" {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, "src")
		}
	})

	t.Run("parse a tsconfig with ./rootDir/ relative", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "./src/"}}`)

		if options.RootDir != "src" {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, "src")
		}
	})

	t.Run("parse a tsconfig with rootDir relative extra dots", func(t *testing.T) {
		options := parseTest(t, ".", `{"compilerOptions": {"rootDir": "./src/./foo/../"}}`)

		if options.RootDir != "src" {
			t.Errorf("ParseTsConfigOptions: RootDir\nactual:   %s\nexpected:  %s\n", options.RootDir, "src")
		}
	})

	t.Run("parse tsconfig files with relaxed json", func(t *testing.T) {
		parseTest(t, ".", `{}`)
		parseTest(t, ".", `{"compilerOptions": {}}`)
		parseTest(t, ".", `
			{
				"compilerOptions": {
					"rootDir": "src",
					"baseUrl": ".",
				},
			}
		`)
		parseTest(t, ".", `
			{
				"compilerOptions": {
					// line comment
					"paths": {
						"x": ["./y.ts"], // trailing with comments
					},
					"baseUrl": ".",
				},
			}
		`)
	})

	t.Run("tsconfig paths inheritance", func(t *testing.T) {

		// Mock a config manually to set a custom Rel path (like an external tsconfig was loaded)
		config := &TsConfig{
			ConfigDir: "tsconfig_test",
			Paths: &TsConfigPaths{
				Rel: "../libs/ts/liba",
				Map: map[string][]string{
					"@org/liba/*": {"src/*"},
				},
			},
		}

		assertExpand(t, config, "@org/liba/test", "libs/ts/liba/src/test", "tsconfig_test/@org/liba/test")
	})

	t.Run("tsconfig paths expansion basic", func(t *testing.T) {
		// Initial request: https://github.com/aspect-build/aspect-cli/issues/396
		config := parseTest(t, "tsconfig_test", `{
			"compilerOptions": {
			  "declaration": true,
			  "baseUrl": ".",
			  "paths": {
				"@org/*": [
				  "b/src/*"
				]
			  }
			}
		  }`)

		assertExpand(t, config, "@org/lib", "tsconfig_test/b/src/lib", "tsconfig_test/@org/lib")
	})

	t.Run("tsconfig paths jquery example", func(t *testing.T) {
		// jQuery examples from
		// https://www.typescriptlang.org/docs/handbook/module-resolution.html#path-mapping

		config1 := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": ".",
			  "paths": {
				"jquery": ["node_modules/jquery/dist/jquery"]
			  }
			}
		  }`)
		assertExpand(t, config1, "jquery", "node_modules/jquery/dist/jquery", "jquery")

		config2 := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": "src",
			  "paths": {
				"jquery": ["../node_modules/jquery/dist/jquery"]
			  }
			}
		  }`)
		assertExpand(t, config2, "jquery", "node_modules/jquery/dist/jquery", "src/jquery")
	})

	t.Run("tsconfig paths generated example", func(t *testing.T) {
		// 'generated' example from
		// https://www.typescriptlang.org/docs/handbook/module-resolution.html#path-mapping

		config1 := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": ".",
			  "paths": {
				"*": ["*", "generated/*"]
			  }
			}
		  }`)
		assertExpand(t, config1, "x", "x", "generated/x", "x")

		config2 := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": "foo",
			  "paths": {
				"*": ["*", "../generated/*"]
			  }
			}
		  }`)
		assertExpand(t, config2, "x", "foo/x", "generated/x", "foo/x")
	})

	t.Run("tsconfig paths expansion", func(t *testing.T) {
		config := parseTest(t, "tsconfig_test", `{
				"compilerOptions": {
					"baseUrl": ".",
					"paths": {
						"test0": ["./test0-success.ts"],
						"test1/*": ["./test1-success.ts"],
						"test2/*": ["./test2-success/*"],
						"t*t3/foo": ["./test3-succ*s.ts"],
						"test4/*": ["./test4-first/*", "./test4-second/*"],
						"test5/*": ["./test5-first/*", "./test5-second/*"]
					}
				}
			}`)

		assertExpand(t, config, "test0", "tsconfig_test/test0-success.ts", "tsconfig_test/test0")
		assertExpand(t, config, "test1/bar", "tsconfig_test/test1-success.ts", "tsconfig_test/test1/bar")
		assertExpand(t, config, "test1/foo", "tsconfig_test/test1-success.ts", "tsconfig_test/test1/foo")
		assertExpand(t, config, "test2/foo", "tsconfig_test/test2-success/foo", "tsconfig_test/test2/foo")
		assertExpand(t, config, "test3/x", "tsconfig_test/test3/x")

		assertExpand(t, config, "tXt3/foo", "tsconfig_test/test3-succXs.ts", "tsconfig_test/tXt3/foo")
		assertExpand(t, config, "t123t3/foo", "tsconfig_test/test3-succ123s.ts", "tsconfig_test/t123t3/foo")
		assertExpand(t, config, "t-t3/foo", "tsconfig_test/test3-succ-s.ts", "tsconfig_test/t-t3/foo")

		assertExpand(t, config, "test4/x", "tsconfig_test/test4-first/x", "tsconfig_test/test4-second/x", "tsconfig_test/test4/x")
	})

	t.Run("tsconfig paths expansion star-length tie-breaker", func(t *testing.T) {
		config := parseTest(t, "tsconfig_test", `{
				"compilerOptions": {
					"baseUrl": ".",
					"paths": {
						"lib/*": ["fallback/*"],
						"lib/a": ["a-direct"],
						"l*": ["l-star/*"],
						"lib*": ["lib-star/*"],
						"li*": ["li-star/*"],
						"lib*-suff": ["lib-star-suff/*"]
					}
				}
			}`)

		assertExpand(t, config, "lib/a", "tsconfig_test/a-direct", "tsconfig_test/fallback/a", "tsconfig_test/lib-star/a", "tsconfig_test/li-star/b/a", "tsconfig_test/l-star/ib/a", "tsconfig_test/lib/a")
	})

	t.Run("tsconfig * paths", func(t *testing.T) {
		config := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": ".",
			  "paths": {
				"*": ["sub/*", "*"]
			  }
			}
		  }`)

		assertExpand(t, config, "a", "sub/a", "a", "a")
	})

	t.Run("tsconfig path normalizing", func(t *testing.T) {
		config := parseTest(t, ".", `{
			"compilerOptions": {
			  "baseUrl": ".",
			  "paths": {
				"to-c1": ["a/../b/../c/."],
				"to-c2": ["c"],
				"to-c3": ["./c"],
				"to-c4": ["./c/"],
				"to-c5": ["./a/../c/."],
			  }
			}
		  }`)

		assertExpand(t, config, "to-c1", "c", "to-c1")
		assertExpand(t, config, "to-c2", "c", "to-c2")
		assertExpand(t, config, "to-c3", "c", "to-c3")
		assertExpand(t, config, "to-c4", "c", "to-c4")
		assertExpand(t, config, "to-c5", "c", "to-c5")
	})

	t.Run("tsconfig importHelpers", func(t *testing.T) {
		if parseTest(t, ".", "{}").ImportHelpers {
			t.Errorf("ImportHelpers should be false by default")
		}

		config := parseTest(t, ".", `{
			"compilerOptions": {
			  "importHelpers": true
			}
		  }`)

		if !config.ImportHelpers {
			t.Errorf("ParseTsConfigOptions: ImportHelpers\nactual:   %v\nexpected: %v\n", config.ImportHelpers, true)
		}
	})

	t.Run("tsconfig importHelpers inheritance", func(t *testing.T) {
		// inherit true from base
		inheritTrue, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}
		if !inheritTrue.ImportHelpers {
			t.Errorf("ImportHelpers should be inherited as true from base")
		}

		// inherit false from base
		inheritFalse, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-importhelpers-false-base.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}
		if inheritFalse.ImportHelpers {
			t.Errorf("ImportHelpers should be inherited as false from base")
		}

		// override to false when base has true
		overrideFalse, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-importhelpers-false.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}
		if overrideFalse.ImportHelpers {
			t.Errorf("ImportHelpers should be overridden to false in child")
		}
	})
}

func TestExpandPathsMatch(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configDir string
		pathsRel  string
		input     string
		expected  string
	}{
		// Both ConfigDir and Paths.Rel are "."
		{name: "both dot", configDir: ".", pathsRel: ".", input: "foo", expected: "foo"},
		{name: "both dot relative", configDir: ".", pathsRel: ".", input: "./foo", expected: "foo"},
		{name: "both dot parent", configDir: ".", pathsRel: ".", input: "../b", expected: "../b"},

		// ConfigDir is ".", Paths.Rel is not
		{name: "dot dir, src rel", configDir: ".", pathsRel: "src", input: "foo", expected: "src/foo"},
		{name: "dot dir, parent rel", configDir: ".", pathsRel: "../libs", input: "foo", expected: "../libs/foo"},

		// ConfigDir is not ".", Paths.Rel is "."
		{name: "pkg dir, dot rel", configDir: "packages/app", pathsRel: ".", input: "src/foo", expected: "packages/app/src/foo"},
		{name: "pkg dir, dot rel parent", configDir: "a", pathsRel: ".", input: "../b", expected: "b"},

		// Neither is "."
		{name: "both set", configDir: "packages/app", pathsRel: "src", input: "foo", expected: "packages/app/src/foo"},
		{name: "both set parent rel", configDir: "packages/app", pathsRel: "../libs/ts/liba", input: "src/test", expected: "packages/libs/ts/liba/src/test"},
		{name: "tsconfig_test inherited", configDir: "tsconfig_test", pathsRel: "../libs/ts/liba", input: "src/test", expected: "libs/ts/liba/src/test"},

		// Empty strings (defensive)
		{name: "empty dir, dot rel", configDir: "", pathsRel: ".", input: "foo", expected: "foo"},
		{name: "empty dir, src rel", configDir: "", pathsRel: "src", input: "foo", expected: "src/foo"},
		{name: "both empty", configDir: "", pathsRel: "", input: "foo", expected: "foo"},
		{name: "both empty with empty input", configDir: "", pathsRel: "", input: "", expected: "."},

		// Input with path segments needing Clean
		{name: "input needs clean", configDir: "pkg", pathsRel: ".", input: "./a/../b", expected: "pkg/b"},
		{name: "input with dot segments", configDir: "pkg", pathsRel: "src", input: "./foo", expected: "pkg/src/foo"},
		{name: "absolute input normalized under rel root", configDir: ".", pathsRel: "src", input: "/foo", expected: "src/foo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := TsConfig{
				ConfigDir: tc.configDir,
				Paths:     &TsConfigPaths{Rel: tc.pathsRel},
			}
			actual := config.expandPathsMatch(tc.input)
			if actual != tc.expected {
				t.Errorf("expandPathsMatch(%q):\n\tactual:   %s\n\texpected: %s", tc.input, actual, tc.expected)
			}
		})
	}
}

func TestExpandBaseUrl(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configDir string
		baseUrl   string
		input     string
		expected  string
	}{
		// Both ConfigDir and BaseUrl are "."
		{name: "both dot", configDir: ".", baseUrl: ".", input: "foo", expected: "foo"},

		// ConfigDir is ".", BaseUrl is not
		{name: "dot dir, src base", configDir: ".", baseUrl: "src", input: "foo", expected: "src/foo"},

		// ConfigDir is not ".", BaseUrl is "."
		{name: "pkg dir, dot base", configDir: "packages/app", baseUrl: ".", input: "foo", expected: "packages/app/foo"},

		// Neither is "."
		{name: "both set", configDir: "packages/app", baseUrl: "src", input: "foo", expected: "packages/app/src/foo"},
		{name: "base with parent", configDir: "packages/app", baseUrl: "../lib", input: "foo", expected: "packages/lib/foo"},

		// Empty strings
		{name: "empty dir, dot base", configDir: "", baseUrl: ".", input: "foo", expected: "foo"},
		{name: "both empty", configDir: "", baseUrl: "", input: "foo", expected: "foo"},
		{name: "both empty with empty input", configDir: "", baseUrl: "", input: "", expected: "."},

		// Input with path segments needing Clean
		{name: "input needs clean", configDir: "pkg", baseUrl: ".", input: "./a/../b", expected: "pkg/b"},
		{name: "absolute input normalized under baseUrl", configDir: ".", baseUrl: "src", input: "/foo", expected: "src/foo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := TsConfig{
				ConfigDir: tc.configDir,
				BaseUrl:   tc.baseUrl,
			}
			actual := config.expandBaseUrl(tc.input)
			if actual != tc.expected {
				t.Errorf("expandBaseUrl(%q):\n\tactual:   %s\n\texpected: %s", tc.input, actual, tc.expected)
			}
		})
	}
}

func TestRootDirsInheritance(t *testing.T) {
	t.Run("inherits rootDirs from base when not set in child", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdirs.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if !reflect.DeepEqual(config.VirtualRootDirs, []string{"src", "generated"}) {
			t.Errorf("VirtualRootDirs should be inherited from base\n\tactual:   %v\n\texpected: %v", config.VirtualRootDirs, []string{"src", "generated"})
		}
	})

	t.Run("empty rootDirs array overrides base rootDirs with empty (matches tsc behavior)", func(t *testing.T) {
		// tsc treats rootDirs: [] as an explicit override, not inheritance.
		// Array properties in tsconfig extends are fully replaced, never merged.
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdirs-empty.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if len(config.VirtualRootDirs) != 0 {
			t.Errorf("VirtualRootDirs should be empty when child explicitly sets rootDirs: []\n\tactual:   %v\n\texpected: []", config.VirtualRootDirs)
		}
	})

	t.Run("non-empty rootDirs overrides base rootDirs", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdirs-override.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if !reflect.DeepEqual(config.VirtualRootDirs, []string{"other"}) {
			t.Errorf("VirtualRootDirs should be overridden by child\n\tactual:   %v\n\texpected: %v", config.VirtualRootDirs, []string{"other"})
		}
	})

	t.Run("later base in extends array can clear earlier base's rootDirs with []", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-multi-rootdirs-empty.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if config.VirtualRootDirs == nil {
			t.Errorf("VirtualRootDirs should be non-nil (explicitly set to []) after multi-extends override")
		}
		if len(config.VirtualRootDirs) != 0 {
			t.Errorf("VirtualRootDirs should be empty when a later base sets rootDirs: []\n\tactual:   %v\n\texpected: []", config.VirtualRootDirs)
		}
	})

	t.Run("later base in extends array that merely inherits no-paths must not clear earlier base's paths", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-multi-paths-preserve.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if _, ok := config.Paths.Map["alias-a"]; !ok {
			t.Errorf("alias-a from base.tsconfig.json should be preserved when the later base only inherits no-paths; got Paths.Map=%v", config.Paths.Map)
		}
	})

	t.Run("later base in extends array can reset earlier base's rootDir to \".\"", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-multi-rootdir-reset.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		if config.RootDir != "." {
			t.Errorf("RootDir should be reset to \".\" by later base\n\tactual:   %s\n\texpected: .", config.RootDir)
		}
	})
}

func TestExpandPathsWithRootDirs(t *testing.T) {
	t.Run("rootDirs inherited from base expand relative imports", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdirs.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		assertExpandFrom(t, config, "tests/src/main.ts", "./foo", "tests/src/foo", "tests/generated/foo")
	})

	t.Run("rootDirs inherited from a base in another directory are relative to the base", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/subdir/extends-base-rootdirs.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		assertExpandFrom(t, config, "tests/src/sub/main.ts", "./foo", "tests/src/sub/foo", "tests/generated/sub/foo")
		assertExpandFrom(t, config, "tests/generated/main.ts", "../foo")
		assertExpandFrom(t, config, "tests/subdir/main.ts", "./foo")
	})

	t.Run("empty rootDirs array overrides base so relative imports are not expanded", func(t *testing.T) {
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdirs-empty.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}

		assertExpandFrom(t, config, "tests/src/main.ts", "./foo")
	})

	t.Run("relative imports map the importing file's place in its rootDir", func(t *testing.T) {
		config := parseTest(t, "app", `{"compilerOptions": {"rootDirs": ["src", "gen"]}}`)

		assertExpandFrom(t, config, "app/src/main.ts", "./x", "app/src/x", "app/gen/x")
		assertExpandFrom(t, config, "app/src/sub/main.ts", "./x.ts", "app/src/sub/x.ts", "app/gen/sub/x.ts")
		assertExpandFrom(t, config, "app/gen/sub/main.ts", "./deep/x.js", "app/src/sub/deep/x.js", "app/gen/sub/deep/x.js")
		assertExpandFrom(t, config, "app/gen/sub/main.ts", "../x", "app/src/x", "app/gen/x")
		assertExpandFrom(t, config, "app/src/main.ts", "./sub", "app/src/sub", "app/gen/sub")
	})

	t.Run("relative imports outside every rootDir are not expanded", func(t *testing.T) {
		config := parseTest(t, "app", `{"compilerOptions": {"rootDirs": ["src", "gen"]}}`)

		assertExpandFrom(t, config, "app/other/main.ts", "./x")
		assertExpandFrom(t, config, "app/src/main.ts", "../x")
		assertExpandFrom(t, config, "app/srcx/main.ts", "./x")
	})

	t.Run("the longest rootDir containing the import is stripped", func(t *testing.T) {
		config := parseTest(t, ".", `{"compilerOptions": {"rootDirs": [".", "gen"]}}`)

		assertExpandFrom(t, config, "gen/sub/main.ts", "./x", "sub/x", "gen/sub/x")
		assertExpandFrom(t, config, "sub/main.ts", "./x", "sub/x", "gen/sub/x")
		assertExpandFrom(t, config, "main.ts", "../x")
	})

	t.Run("rootDirs are relative to the tsconfig directory", func(t *testing.T) {
		config := parseTest(t, "app", `{"compilerOptions": {"rootDirs": [".", "../shared"]}}`)

		assertExpandFrom(t, config, "app/sub/main.ts", "./x", "app/sub/x", "shared/sub/x")
	})

	t.Run("rootDirs outside the workspace are dropped", func(t *testing.T) {
		config := parseTest(t, ".", `{"compilerOptions": {"rootDirs": [".", "../outside", ".gen"]}}`)

		assertExpandFrom(t, config, "sub/main.ts", "./x", "sub/x", ".gen/sub/x")
		assertExpandFrom(t, config, "main.ts", "lib/x", "lib/x", "lib/x", ".gen/lib/x")
	})

	t.Run("bare imports are joined to each rootDir after baseUrl", func(t *testing.T) {
		config := parseTest(t, "app", `{"compilerOptions": {"rootDirs": ["src", "gen"]}}`)

		assertExpandFrom(t, config, "app/src/sub/main.ts", "lang/strings", "app/lang/strings", "app/src/lang/strings", "app/gen/lang/strings")
	})
}

func TestTsconfigInheritance(t *testing.T) {
	t.Run("declarationDir inherited from base", func(t *testing.T) {
		// When a parent has an explicit declarationDir, the child inherits it.
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-outdir-declarationdir.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}
		assertEqual(t, config.OutDir, "dist", "outDir inherited")
		if config.DeclarationDir == nil {
			t.Fatalf("declarationDir should be inherited from parent")
		}
		assertEqual(t, *config.DeclarationDir, "types", "declarationDir inherited from parent")
	})

	t.Run("rootDir inherited from base", func(t *testing.T) {
		// rootDir is inherited from the parent config.
		config, err := parseTsConfigJSONFile(make(map[string]*TsConfig), identityResolver, ".", "tests/extends-base-rootdir.json")
		if err != nil {
			t.Fatalf("parseTsConfigJSONFile: %v", err)
		}
		assertEqual(t, config.RootDir, "src", "rootDir inherited from parent")
	})
}
