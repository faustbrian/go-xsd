package compile

import (
	"slices"

	xsd "github.com/faustbrian/go-xsd/v2"
)

// wildcardHas reports whether wildcard lists namespace as one of its tokens.
func wildcardHas(wildcard *xsd.Wildcard, namespace string) bool {
	return slices.Contains(wildcard.Namespaces, namespace)
}
