package python

import (
	"unsafe"

	tree_sitter_python "github.com/tree-sitter/tree-sitter-python/bindings/go"
)

// LanguagePtr returns the raw tree-sitter grammar (`const TSLanguage *`),
// for use with a parsing backend such as common/treesitter NewLanguage().
//
// The grammar comes from the github.com/tree-sitter/tree-sitter-python Go
// module rather than a standalone source archive, so a binary that also links
// that module elsewhere (such as the rules_python Gazelle plugin) holds one
// copy of its C symbols.
func LanguagePtr() unsafe.Pointer {
	return tree_sitter_python.Language()
}
