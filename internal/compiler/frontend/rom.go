package frontend

import (
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/types"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/tools/go/packages"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
)

// Blank lines can separate an embed directive from its variable.
// Only comments after the preceding declaration or grouped spec belong here.
func embedPatterns(file *ast.File, gen *ast.GenDecl, spec *ast.ValueSpec) []string {
	start := file.Package
	for _, decl := range file.Decls {
		if decl == gen {
			break
		}
		start = decl.End()
	}
	for _, other := range gen.Specs {
		if other == spec {
			break
		}
		start = other.End()
	}
	var result []string
	for _, group := range file.Comments {
		if group.Pos() >= spec.Pos() {
			break
		}
		if group.End() <= start {
			continue
		}
		for _, comment := range group.List {
			text, ok := strings.CutPrefix(comment.Text, "//go:embed")
			if !ok || len(text) == 0 || (text[0] != ' ' && text[0] != '\t') {
				continue
			}
			for text = strings.TrimSpace(text); text != ""; text = strings.TrimSpace(text) {
				var pattern string
				if text[0] == '"' || text[0] == '`' {
					quoted, err := strconv.QuotedPrefix(text)
					if err != nil {
						return nil
					}
					pattern, err = strconv.Unquote(quoted)
					if err != nil {
						return nil
					}
					text = text[len(quoted):]
				} else if i := strings.IndexFunc(text, unicode.IsSpace); i >= 0 {
					pattern, text = text[:i], text[i:]
				} else {
					pattern, text = text, ""
				}
				result = append(result, pattern)
			}
		}
	}
	return result
}

// A directory match includes its descendants. Hidden entries are excluded
// only below that match, unless the directive explicitly requests all files.
func embedMatch(pattern, rel string) bool {
	pattern, all := strings.CutPrefix(pattern, "all:")
	for {
		if match, _ := path.Match(pattern, rel); match {
			return true
		}
		dir, leaf := path.Split(rel)
		if dir == "" || !all && (strings.HasPrefix(leaf, ".") || strings.HasPrefix(leaf, "_")) {
			return false
		}
		rel = strings.TrimSuffix(dir, "/")
	}
}

func embeddedFilesFor(pkg *packages.Package, patterns []string) []string {
	if len(patterns) == 0 || len(pkg.GoFiles) == 0 {
		return nil
	}
	base := filepath.Dir(pkg.GoFiles[0])
	seen := map[string]bool{}
	var result []string
	for _, file := range pkg.EmbedFiles {
		rel, err := filepath.Rel(base, file)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		for _, pattern := range patterns {
			if embedMatch(pattern, rel) && !seen[file] {
				seen[file] = true
				result = append(result, file)
			}
		}
	}
	sort.Strings(result)
	return result
}

func packageROM(pkg *packages.Package, tracer *source.ASTTracer) (*ROMDeclaration, []error) {
	var found *ROMDeclaration
	var errs []error
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok.String() != "var" {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				for _, name := range vs.Names {
					obj, ok := pkg.TypesInfo.Defs[name].(*types.Var)
					if !ok {
						continue
					}
					id := typeID(obj.Type())
					if id != rootID("ROMValues") && id != rootID("ROMFile") {
						continue
					}
					if found != nil {
						errs = append(errs, fmt.Errorf("multiple ROM declarations"))
						continue
					}
					rom := &ROMDeclaration{PackagePath: pkg.PkgPath, Variable: name.Name, Pos: pkg.Fset.Position(name.Pos())}
					if id == rootID("ROMValues") {
						binding, err := tracer.EvalObject(obj)
						if err != nil {
							errs = append(errs, fmt.Errorf("%s: ROMValues must be statically evaluable: %w", name.Name, err))
							continue
						}
						if err := pureStaticError(binding.Value, "ROMValues"); err != nil {
							errs = append(errs, err)
							continue
						}
						elements, ok := staticElements(binding.Value)
						if !ok {
							errs = append(errs, fmt.Errorf("%s: ROMValues must be a static sequence", name.Name))
							continue
						}
						for _, element := range elements {
							f, valid := staticNumber(element)
							if !valid {
								errs = append(errs, fmt.Errorf("%s: ROM value must be numeric", name.Name))
								continue
							}
							rom.Values = append(rom.Values, float32(f))
						}
						rom.Bytes = make([]byte, 4*len(rom.Values))
						for i, value := range rom.Values {
							binary.LittleEndian.PutUint32(rom.Bytes[4*i:], math.Float32bits(value))
						}
					} else {
						files := embeddedFilesFor(pkg, embedPatterns(file, gen, vs))
						if len(files) != 1 {
							errs = append(errs, declarationError(pkg, name.Pos(), "%s: ROMFile requires exactly one embedded file; narrow the go:embed pattern", name.Name))
							continue
						}
						data, err := os.ReadFile(files[0])
						if err != nil {
							errs = append(errs, err)
							continue
						}
						if len(data)%4 != 0 {
							errs = append(errs, fmt.Errorf("%s: ROM file length must be divisible by 4", name.Name))
							continue
						}
						rom.File = files[0]
						rom.Bytes = data
						for i := 0; i < len(data); i += 4 {
							rom.Values = append(rom.Values, math.Float32frombits(binary.LittleEndian.Uint32(data[i:])))
						}
					}
					found = rom
				}
			}
		}
	}
	return found, errs
}
