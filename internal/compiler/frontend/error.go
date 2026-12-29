package frontend

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"unicode/utf8"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

type ErrTypeParseFailed struct {
	Pos token.Position
	Msg string

	TypeSpec *ast.TypeSpec
}

func (err *ErrTypeParseFailed) Error() string {
	return fmt.Sprintf(
		"%s:%d:%d: %s could not be parsed (%s)",
		err.Pos.Filename, err.Pos.Line, err.Pos.Column,
		source.TypeSpecString(err.TypeSpec), err.Msg,
	)
}

// Check names before encoding: JSON replaces invalid bytes with U+FFFD,
// which can turn two distinct names into the same string.
func checkNames(pkg *packages.Package, owner *types.Var, errs *[]error, names ...string) {
	for _, name := range names {
		if utf8.ValidString(name) {
			continue
		}
		pos := owner.Pos()
		if !owner.IsField() {
			if expr, ok := variableInitializer(pkg, owner); ok {
				ast.Inspect(expr, func(n ast.Node) bool {
					if pos != owner.Pos() {
						return false
					}
					if e, ok := n.(ast.Expr); ok {
						v := pkg.TypesInfo.Types[e].Value
						if v != nil && v.Kind() == constant.String && constant.StringVal(v) == name {
							pos = e.Pos()
							return false
						}
					}
					return true
				})
			}
		}
		*errs = append(*errs, declarationError(pkg, pos, "invalid UTF-8 in name %q; use valid UTF-8 text", name))
	}
}

func declarationLocation(pkg *packages.Package, pos token.Pos) string {
	loc := sourcePos(pkg, pos)
	return fmt.Sprintf("%s:%d:%d", loc.File, loc.Line, loc.Column)
}

func declarationError(pkg *packages.Package, pos token.Pos, format string, args ...any) error {
	return fmt.Errorf("%s: %s", declarationLocation(pkg, pos), fmt.Sprintf(format, args...))
}
