// Package refinement is the runtime support used by generated refinements.
package refinement

import "fmt"

// Error identifies the field whose generated predicate rejected its value.
// Its text omits the rejected value, which may contain sensitive input.
type Error struct {
	TypeName  string
	Message   string
	Field     string
	Predicate string
	Value     any
}

func (e *Error) Error() string {
	return fmt.Sprintf("refinement violated for %s.%s", e.Message, e.Field)
}

// UninitializedError reports use of a refined value's zero value.
type UninitializedError struct {
	TypeName string
}

func (e *UninitializedError) Error() string {
	return fmt.Sprintf("uninitialized refined value: %s", e.TypeName)
}
