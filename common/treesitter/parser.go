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

package treesitter

import (
	"fmt"
	"iter"
	"path"
	"strings"
	"unsafe"

	BazelLog "github.com/aspect-build/aspect-gazelle/common/logger"
	sitter "github.com/tree-sitter/go-tree-sitter"
)

// Background tree deletion channel. Trees are sent here from Close() and
// deleted by a pool of goroutines, so the ts_tree_delete CGo call does not
// block parsing from completing.
var treeDeleteCh = make(chan *sitter.Tree, 128)

func init() {
	for range 3 {
		go func() {
			for t := range treeDeleteCh {
				t.Close()
			}
		}()
	}
}

type LanguageGrammar string

const (
	Kotlin      LanguageGrammar = "kotlin"
	Starlark    LanguageGrammar = "starlark"
	Typescript  LanguageGrammar = "typescript"
	TypescriptX LanguageGrammar = "tsx"
	JSON        LanguageGrammar = "json"
	Java        LanguageGrammar = "java"
	Go          LanguageGrammar = "go"
	Rust        LanguageGrammar = "rust"
	Ruby        LanguageGrammar = "ruby"
	HCL         LanguageGrammar = "hcl"
	Python      LanguageGrammar = "python"
)

// Language is an opaque grammar handle, sealed to this package so the
// parsing backend can change without affecting callers.
type Language interface {
	Grammar() LanguageGrammar

	// sitterLang seals the interface to in-package implementations.
	sitterLang() *sitter.Language
}

// NewLanguage wraps a raw tree-sitter grammar (`const TSLanguage *`).
func NewLanguage(grammar LanguageGrammar, langPtr unsafe.Pointer) Language {
	return &treeLanguage{
		grammar: grammar,
		lang:    sitter.NewLanguage(langPtr),
	}
}

type treeLanguage struct {
	grammar LanguageGrammar
	lang    *sitter.Language
}

var _ Language = (*treeLanguage)(nil)

func (tree *treeLanguage) Grammar() LanguageGrammar {
	return tree.grammar
}

func (tree *treeLanguage) sitterLang() *sitter.Language {
	return tree.lang
}

func (tree *treeLanguage) String() string {
	return fmt.Sprintf("treeLanguage{grammar: %q}", tree.grammar)
}

// ASTQueryResult is the captures of a single query match (capture name ->
// source text). It is an alias for the plain map so callers can index it and
// pass it on without conversion.
type ASTQueryResult = map[string]string

type AST interface {
	// Query yields the captures of each match.
	Query(query TreeQuery) iter.Seq[ASTQueryResult]
	QueryErrors() []error

	// Release all resources related to this AST.
	// The AST is most likely no longer usable after this call.
	Close()
}
type treeAst struct {
	lang       Language
	filePath   string
	sourceCode []byte

	sitterTree *sitter.Tree
}

var _ AST = (*treeAst)(nil)

func (tree *treeAst) Close() {
	t := tree.sitterTree
	tree.sitterTree = nil
	tree.sourceCode = nil
	if t != nil {
		// Pass the tree to the background deletion channel and nil out the reference here
		treeDeleteCh <- t
	}
}

func (tree *treeAst) String() string {
	return fmt.Sprintf("treeAst{\n lang: %q,\n filePath: %q,\n AST:\n  %v\n}", tree.lang.Grammar(), tree.filePath, tree.sitterTree.RootNode().ToSexp())
}

func PathToLanguage(p string) LanguageGrammar {
	lang, found := lookupPathLanguage(p)
	if !found {
		// TODO: allow override or fallback language for files
		BazelLog.Fatalf("Unknown source file extension %q", path.Ext(p))
	}
	return lang
}

// Based on https://github.com/github-linguist/linguist/blob/master/lib/linguist/languages.yml
var extLanguages = map[string]LanguageGrammar{
	"go": Go,

	"rs": Rust,

	"kt":  Kotlin,
	"ktm": Kotlin,
	"kts": Kotlin,

	"bzl": Starlark,

	"ts":  Typescript,
	"cts": Typescript,
	"mts": Typescript,
	"js":  Typescript,
	"mjs": Typescript,
	"cjs": Typescript,

	"tsx": TypescriptX,
	"jsx": TypescriptX,

	"java": Java,
	"jav":  Java,
	"jsh":  Java,
	"json": JSON,

	"hcl":    HCL,
	"nomad":  HCL,
	"tf":     HCL,
	"tfvars": HCL,
	"tofu":   HCL,

	// Not commonly used, although linguist says this is HCL.
	// "workflow": HCL,

	"rb":       Ruby,
	"rake":     Ruby,
	"gemspec":  Ruby,
	"podspec":  Ruby,
	"thor":     Ruby,
	"jbuilder": Ruby,
	"rabl":     Ruby,

	"py":  Python,
	"pyw": Python,
	"pyi": Python,
}

// In theory, this is a mirror of
// https://github.com/github-linguist/linguist/blob/master/lib/linguist/languages.yml
func lookupPathLanguage(p string) (LanguageGrammar, bool) {
	ext := strings.TrimPrefix(path.Ext(p), ".")
	lang, found := extLanguages[ext]
	return lang, found
}

func ParseSourceCode(lang Language, filePath string, sourceCode []byte) (AST, error) {
	parser := sitter.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(lang.sitterLang()); err != nil {
		return nil, fmt.Errorf("%s grammar: %w", lang.Grammar(), err)
	}

	tree := parser.Parse(sourceCode, nil)
	if tree == nil {
		return nil, fmt.Errorf("failed to parse %q", filePath)
	}

	return &treeAst{lang: lang, filePath: filePath, sourceCode: sourceCode, sitterTree: tree}, nil
}
