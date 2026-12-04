package treesitter

import (
	"fmt"

	sitter "github.com/tree-sitter/go-tree-sitter"
)

// A compiled tree-sitter query with its capture names cached, so mapping a
// match's captures to names needs no cgo calls.
//
// The binding evaluates the standard text predicates (#eq?, #match?,
// #any-of? and their negated and any- forms) as it yields each match.
type sitterQuery struct {
	q            *sitter.Query
	captureNames []string
}

var _ TreeQuery = (*sitterQuery)(nil)

func (q *sitterQuery) sealedQuery() {}

func newSitterQuery(lang *sitter.Language, query string) (*sitterQuery, error) {
	q, qerr := sitter.NewQuery(lang, query)
	if qerr != nil {
		return nil, queryCompileError(qerr)
	}

	return &sitterQuery{
		q:            q,
		captureNames: q.CaptureNames(),
	}, nil
}

// queryCompileError renders a query compile error as
// "invalid <kind> ['<name>'] at line <row> column <col>", with rows counted
// from 1 and columns from 0, followed by the offending line and a caret for
// errors that point at a position rather than a name.
func queryCompileError(e *sitter.QueryError) error {
	line, col := e.Row+1, e.Column
	switch e.Kind {
	case sitter.QueryErrorNodeType:
		return fmt.Errorf("invalid node type '%s' at line %d column %d", e.Message, line, col)
	case sitter.QueryErrorField:
		return fmt.Errorf("invalid field '%s' at line %d column %d", e.Message, line, col)
	case sitter.QueryErrorCapture:
		return fmt.Errorf("invalid capture '%s' at line %d column %d", e.Message, line, col)
	case sitter.QueryErrorSyntax:
		return fmt.Errorf("invalid syntax at line %d column %d\n%s", line, col, e.Message)
	case sitter.QueryErrorStructure:
		return fmt.Errorf("invalid structure at line %d column %d\n%s", line, col, e.Message)
	case sitter.QueryErrorPredicate:
		return fmt.Errorf("invalid predicate at line %d: %s", line, e.Message)
	default:
		return fmt.Errorf("invalid query: %s", e.Message)
	}
}
