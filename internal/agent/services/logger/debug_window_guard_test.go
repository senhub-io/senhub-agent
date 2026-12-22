package logger

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var debugWindowGuardRawKey = regexp.MustCompile(`^(line|message|msg|body|payload|output|stdout|stderr|xml|data|response|response_body|raw|content|record|text|entry|command|tags)$`)

var debugWindowGuardAllowed = map[string]string{
	"agent/probes/subcollect":  "message is a caller-supplied literal",
	"agent/windows/pdh":        "PDH status text, no external content",
	"agent/probes/network":     "WMI query text written by the agent",
	"agent/probes/cpu":         "tags of the probe's own host metrics, built by the agent",
	"agent/probes/memory":      "tags of the probe's own host metrics, built by the agent",
	"agent/probes/logicaldisk": "tags of the probe's own host metrics, built by the agent",
}

type debugWindowGuardFile struct {
	path string
	file *ast.File
}

type debugWindowGuardRawSite struct {
	location string
}

type debugWindowGuardDirectory struct {
	files        []debugWindowGuardFile
	modules      []string
	moduleSeen   map[string]struct{}
	firstRawSite *debugWindowGuardRawSite
}

func TestDebugWindowExcludesEveryModuleLoggingRawContentAtDebug(t *testing.T) {
	fset := token.NewFileSet()
	root := filepath.Join("..", "..", "..")
	directories := make(map[string]*debugWindowGuardDirectory)
	var directoryOrder []string

	err := filepath.Walk(root, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			if info.Name() == "testdata" || info.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(info.Name(), "_test.go") {
			return nil
		}

		parsed, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Errorf("parse %s: %v", path, parseErr)
			return nil
		}

		dir := filepath.Dir(path)
		directory := directories[dir]
		if directory == nil {
			directory = &debugWindowGuardDirectory{moduleSeen: make(map[string]struct{})}
			directories[dir] = directory
			directoryOrder = append(directoryOrder, dir)
		}
		directory.files = append(directory.files, debugWindowGuardFile{path: path, file: parsed})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}

	rawDirectoryCount := 0
	totalModules := 0
	for _, dir := range directoryOrder {
		directory := directories[dir]
		debugWindowGuardScanDirectory(fset, directory)
		if directory.firstRawSite != nil {
			rawDirectoryCount++
		}
		totalModules += len(directory.modules)
	}

	if rawDirectoryCount < 3 {
		t.Fatalf("debug window guard found raw sites in only %d directories; want at least 3", rawDirectoryCount)
	}
	if totalModules == 0 {
		t.Fatal("debug window guard found no module names")
	}

	for _, dir := range directoryOrder {
		directory := directories[dir]
		if directory.firstRawSite == nil {
			continue
		}

		slashDir := filepath.ToSlash(dir)
		allowed := false
		for suffix := range debugWindowGuardAllowed {
			if strings.HasSuffix(slashDir, suffix) {
				allowed = true
				break
			}
		}
		if allowed {
			continue
		}

		for _, module := range directory.modules {
			if !DebugWindowExcluded(module) {
				t.Errorf(
					"%s: module %q logs raw content at debug level at %s; add it to debugWindowExclusions or to the allowed list with a reason",
					slashDir,
					module,
					directory.firstRawSite.location,
				)
			}
		}
		if len(directory.modules) == 0 {
			t.Errorf(
				"%s: raw content is logged at debug level at %s, but the module name could not be resolved; the debug window guard cannot tell whether it is excluded",
				slashDir,
				directory.firstRawSite.location,
			)
		}
	}
}

func debugWindowGuardScanDirectory(fset *token.FileSet, directory *debugWindowGuardDirectory) {
	constants := debugWindowGuardStringConstants(directory.files)

	for _, file := range directory.files {
		ast.Inspect(file.file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}

			if module, ok := debugWindowGuardModuleName(call, constants); ok && !strings.Contains(module, "test") {
				if _, exists := directory.moduleSeen[module]; !exists {
					directory.moduleSeen[module] = struct{}{}
					directory.modules = append(directory.modules, module)
				}
			}

			if directory.firstRawSite == nil && debugWindowGuardIsRawDebugSite(call) {
				position := fset.Position(call.Pos())
				directory.firstRawSite = &debugWindowGuardRawSite{
					location: position.Filename + ":" + strconv.Itoa(position.Line),
				}
			}
			return true
		})
	}
}

func debugWindowGuardStringConstants(files []debugWindowGuardFile) map[string]string {
	constants := make(map[string]string)
	for _, file := range files {
		for _, declaration := range file.file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				values, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range values.Names {
					if i >= len(values.Values) {
						continue
					}
					if value, ok := debugWindowGuardStringLiteral(values.Values[i]); ok {
						constants[name.Name] = value
					}
				}
			}
		}
	}
	return constants
}

func debugWindowGuardModuleName(call *ast.CallExpr, constants map[string]string) (string, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "NewModuleLogger" || len(call.Args) < 2 {
		return "", false
	}
	return debugWindowGuardModuleValue(call.Args[1], constants)
}

func debugWindowGuardModuleValue(expr ast.Expr, constants map[string]string) (string, bool) {
	switch value := expr.(type) {
	case *ast.BasicLit:
		return debugWindowGuardStringLiteral(value)
	case *ast.BinaryExpr:
		if value.Op != token.ADD {
			return "", false
		}
		if literal, ok := debugWindowGuardStringLiteral(value.X); ok {
			identifier, ok := value.Y.(*ast.Ident)
			if !ok {
				return "", false
			}
			constant, ok := constants[identifier.Name]
			return literal + constant, ok
		}
		if literal, ok := debugWindowGuardStringLiteral(value.Y); ok {
			identifier, ok := value.X.(*ast.Ident)
			if !ok {
				return "", false
			}
			constant, ok := constants[identifier.Name]
			return constant + literal, ok
		}
	}
	return "", false
}

func debugWindowGuardStringLiteral(expr ast.Expr) (string, bool) {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	value, err := strconv.Unquote(literal.Value)
	return value, err == nil
}

func debugWindowGuardIsStringLiteral(expr ast.Expr) bool {
	literal, ok := expr.(*ast.BasicLit)
	return ok && literal.Kind == token.STRING
}

func debugWindowGuardIsRawDebugSite(call *ast.CallExpr) bool {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}

	finalMethod := selector.Sel.Name
	if finalMethod != "Msg" && finalMethod != "Msgf" && finalMethod != "Send" {
		return false
	}
	if finalMethod == "Send" && len(call.Args) != 0 {
		return false
	}

	var chain []*ast.CallExpr
	debugWindowGuardAppendCallChain(call, &chain)

	hasDebug := false
	hasRawField := false
	for _, chainedCall := range chain {
		method, ok := debugWindowGuardMethodName(chainedCall)
		if !ok {
			continue
		}
		if method == "Debug" && len(chainedCall.Args) == 0 {
			hasDebug = true
		}

		switch method {
		case "Str", "Bytes", "Any", "Interface", "RawJSON", "Strs":
			if len(chainedCall.Args) == 0 {
				continue
			}
			key, ok := debugWindowGuardStringLiteral(chainedCall.Args[0])
			if ok && debugWindowGuardRawKey.MatchString(key) {
				hasRawField = true
			}
		}
	}

	if !hasDebug {
		return false
	}
	if hasRawField {
		return true
	}

	switch finalMethod {
	case "Msg", "Msgf":
		return len(call.Args) > 0 && !debugWindowGuardIsStringLiteral(call.Args[0])
	default:
		return false
	}
}

func debugWindowGuardAppendCallChain(expr ast.Expr, calls *[]*ast.CallExpr) {
	switch value := expr.(type) {
	case *ast.CallExpr:
		*calls = append(*calls, value)
		debugWindowGuardAppendCallChain(value.Fun, calls)
	case *ast.SelectorExpr:
		debugWindowGuardAppendCallChain(value.X, calls)
	case *ast.ParenExpr:
		debugWindowGuardAppendCallChain(value.X, calls)
	}
}

func debugWindowGuardMethodName(call *ast.CallExpr) (string, bool) {
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	return selector.Sel.Name, true
}
