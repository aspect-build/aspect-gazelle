package treesitter

import (
	"bytes"
	"fmt"
	"iter"
	"strings"
	"sync"

	BazelLog "github.com/aspect-build/aspect-gazelle/common/logger"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

var ErrorsQuery = `(ERROR) @error`

// TreeQuery is an opaque compiled query from GetQuery, sealed to this package.
type TreeQuery interface {
	sealedQuery()
}

// A cache of parsed queries per language
var queryCache = sync.Map{}

func GetQuery(lang Language, queryStr string) (TreeQuery, error) {
	key := string(lang.Grammar()) + ":" + queryStr

	q, found := queryCache.Load(key)
	if !found {
		sq, err := newSitterQuery(lang.sitterLang(), queryStr)
		if err != nil {
			return nil, err
		}
		var loaded bool
		q, loaded = queryCache.LoadOrStore(key, sq)
		if loaded {
			// Another caller cached the same query first; free this copy.
			sq.q.Close()
		}
	}
	return q.(*sitterQuery), nil
}

func (tree *treeAst) Query(query TreeQuery) iter.Seq[ASTQueryResult] {
	return func(yield func(ASTQueryResult) bool) {
		// TreeQuery is sealed; *sitterQuery is the only implementation.
		q := query.(*sitterQuery)

		qc := sitter.NewQueryCursor()
		defer qc.Close()
		matches := qc.Matches(q.q, tree.sitterTree.RootNode(), tree.sourceCode)

		for m := matches.Next(); m != nil; m = matches.Next() {
			if !yield(tree.mapQueryMatchCaptures(m, q)) {
				break
			}
		}
	}
}

func (tree *treeAst) mapQueryMatchCaptures(m *sitter.QueryMatch, q *sitterQuery) ASTQueryResult {
	captures := make(map[string]string, len(m.Captures))
	for _, c := range m.Captures {
		captures[q.captureNames[c.Index]] = c.Node.Utf8Text(tree.sourceCode)
	}

	return captures
}

// Create an error for each parse error.
func (tree *treeAst) QueryErrors() []error {
	node := tree.sitterTree.RootNode()
	if !node.HasError() {
		return nil
	}

	var errors []error

	query, err := GetQuery(tree.lang, ErrorsQuery)
	if err != nil {
		BazelLog.Fatalf("Failed to create util 'ErrorsQuery': %v", err)
	}
	q := query.(*sitterQuery)

	qc := sitter.NewQueryCursor()
	defer qc.Close()
	matches := qc.Matches(q.q, node, tree.sourceCode)

	for m := matches.Next(); m != nil; m = matches.Next() {
		for _, c := range m.Captures {
			at := c.Node.StartPosition()
			errors = append(errors, queryErrorAt(tree.sourceCode, at.Row, at.Column, c.Node.StartByte()))
		}
	}

	return errors
}

// queryErrorAt renders the error's source line with a caret at the error
// position, from plain position data rather than AST navigation.
func queryErrorAt(source []byte, row, col, startByte uint) error {
	// col is the byte offset within the line.
	lineStart := int(startByte - col)
	lineEnd := len(source)
	if i := bytes.IndexByte(source[startByte:], '\n'); i >= 0 {
		lineEnd = int(startByte) + i
	}

	pre := fmt.Sprintf("     %d: ", row+1)
	arw := strings.Repeat(" ", len(pre)+int(col)) + "^"

	return fmt.Errorf("%s%s\n%s", pre, source[lineStart:lineEnd], arw)
}
