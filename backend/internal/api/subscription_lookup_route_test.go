package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// Both subscription handlers have the same HTTP signature. Check the route
// contract so the tenant's current subscription cannot replace email lookup.
func TestAdminEmailLookupRoutesToAdminSubscription(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	require.NoError(t, err)
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		literal, ok := call.Args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		route, err := strconv.Unquote(literal.Value)
		if err != nil || route != "GET /api/admin/subscriptions/{email}" {
			return true
		}
		found = true
		guard, ok := call.Args[1].(*ast.CallExpr)
		require.True(t, ok, "email lookup must remain authorization-wrapped")
		if !ok {
			return false
		}
		middleware, ok := guard.Fun.(*ast.Ident)
		require.True(t, ok)
		if ok {
			require.Equal(t, "superAdmin", middleware.Name)
		}
		require.Len(t, guard.Args, 1)
		handler, ok := guard.Args[0].(*ast.SelectorExpr)
		require.True(t, ok)
		if ok {
			require.Equal(t, "getAdminSubscription", handler.Sel.Name)
		}
		return false
	})
	require.True(t, found, "email subscription lookup route must be registered")
}
