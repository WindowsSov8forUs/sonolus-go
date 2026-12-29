package frontend

import (
	"fmt"
	"go/ast"
	"go/token"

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

func declarationLocation(pkg *packages.Package, pos token.Pos) string {
	loc := sourcePos(pkg, pos)
	return fmt.Sprintf("%s:%d:%d", loc.File, loc.Line, loc.Column)
}

func declarationError(pkg *packages.Package, pos token.Pos, format string, args ...any) error {
	return fmt.Errorf("%s: %s", declarationLocation(pkg, pos), fmt.Sprintf(format, args...))
}
