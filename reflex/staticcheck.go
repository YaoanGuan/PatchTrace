// Package reflex implements the sandboxed JavaScript reflex runtime used by
// the v3 decision layer. Reflexes are small parameterised programs that can
// run a bounded sequence of whitelisted sandbox tools and then report a fact,
// a stop signal or a defer back to the Reason stage.
//
// The runtime is deliberately hostile to arbitrary JavaScript: every program is
// statically screened, executed in a fresh goja VM that only receives a handful
// of primitive callbacks, and is bounded by an execution deadline and an output
// budget. It never exposes Node/browser globals, the filesystem outside the
// project workdir, or a network.
package reflex

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/dop251/goja/ast"
	"github.com/dop251/goja/parser"

	"AIxVuln/evidence"
)

// ErrForbidden is returned when a program references a dynamic-eval or
// host-escape identifier. It is wrapped, so errors.Is works.
var ErrForbidden = errors.New("reflex: forbidden construct")

// ErrInvalid reports a malformed program or invalid runtime input. It aliases
// the evidence sentinel so callers can match either reflex.ErrInvalid or
// evidence.ErrInvalid.
var ErrInvalid = evidence.ErrInvalid

// forbiddenIdentifiers are rejected wherever they appear in the AST, including
// as property names. This is deliberately conservative: `foo.constructor` or
// `{constructor: 1}` is rejected even when it is harmless.
//
// The trade-off is intentional. Allowing property names would require the
// checker to understand every object shape a reflex might touch and every way
// a host object could be reached through a benign-looking property. The list
// is small and reflex authors have no legitimate reason to name a property
// `prototype`, `constructor` or `__proto__`, so the false-positive cost is low
// and the escape surface is closed.
var forbiddenIdentifiers = map[string]struct{}{
	"eval":        {},
	"Function":    {},
	"require":     {},
	"process":     {},
	"fetch":       {},
	"import":      {},
	"globalThis":  {},
	"__proto__":   {},
	"constructor": {},
	"prototype":   {},
	"Proxy":       {},
	"Reflect":     {},
	"WebAssembly": {},
}

var identifierType = reflect.TypeOf(ast.Identifier{})

const astPkgPath = "github.com/dop251/goja/ast"

// StaticCheck parses src and rejects programs that can break out of the
// whitelisted sandbox or that lack the required top-level `run` entry point.
//
// It returns ErrForbidden for a forbidden identifier and ErrInvalid for a
// parse error or a missing entry point. Both are wrapped.
//
// Accepted defense-in-depth residual: a property name assembled at runtime
// (for example `o["con" + "structor"]`) is invisible to this AST walk. The
// runtime never exposes host objects (inputs are JSON-copied, primitives are
// closures) and native code is not available, so that route reaches only
// plain JS built-ins. This bypass is accepted; do not treat the static screen
// as the sole boundary.
func StaticCheck(src string) error {
	prog, err := parser.ParseFile(nil, "reflex.js", src, 0)
	if err != nil {
		return fmt.Errorf("%w: parse: %v", ErrInvalid, err)
	}
	if name, ok := findForbidden(reflect.ValueOf(prog), 0); ok {
		return fmt.Errorf("%w: identifier %q is not allowed", ErrForbidden, name)
	}
	if !hasTopLevelRun(prog) {
		return fmt.Errorf("%w: program must declare a top-level function run", ErrInvalid)
	}
	return nil
}

// hasTopLevelRun reports whether the program declares `function run(...)`. A
// function expression assigned to a variable does not satisfy the contract.
func hasTopLevelRun(prog *ast.Program) bool {
	for _, stmt := range prog.Body {
		fd, ok := stmt.(*ast.FunctionDeclaration)
		if !ok || fd.Function == nil || fd.Function.Name == nil {
			continue
		}
		if fd.Function.Name.Name.String() == "run" {
			return true
		}
	}
	return false
}

// forbiddenPropertyKey inspects the constant string key of an object-literal
// property or a bracket member expression. The goja parser stores reserved
// words used as object keys (`{import: 1}`) and quoted member accesses
// (`o["constructor"]`) as StringLiteral nodes, which the identifier walk would
// otherwise miss.
func forbiddenPropertyKey(v reflect.Value) (string, bool) {
	switch node := v.Interface().(type) {
	case ast.PropertyKeyed:
		return forbiddenStringKey(node.Key)
	case *ast.PropertyKeyed:
		return forbiddenStringKey(node.Key)
	case ast.BracketExpression:
		return forbiddenStringKey(node.Member)
	case *ast.BracketExpression:
		return forbiddenStringKey(node.Member)
	}
	return "", false
}

func forbiddenStringKey(expr ast.Expression) (string, bool) {
	lit, ok := expr.(*ast.StringLiteral)
	if !ok {
		return "", false
	}
	for _, name := range []string{lit.Literal, lit.Value.String()} {
		if _, bad := forbiddenIdentifiers[name]; bad {
			return name, true
		}
	}
	return "", false
}

// findForbidden walks the AST generically with reflection. The goja AST has no
// exported walker, and enumerating every node type by hand would silently miss
// newly added nodes; reflection over the ast package keeps the screen total.
// Values from other packages (file.File, file.Idx, unistring.String, ...) are
// not descended into.
func findForbidden(v reflect.Value, depth int) (string, bool) {
	// Guards against pathologically nested or (defensively) cyclic input. Real
	// programs are far shallower than this.
	if !v.IsValid() || depth > 2000 {
		return "", false
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			return "", false
		}
		return findForbidden(v.Elem(), depth+1)
	case reflect.Ptr:
		if v.IsNil() {
			return "", false
		}
		return findForbidden(v.Elem(), depth+1)
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if name, ok := findForbidden(v.Index(i), depth+1); ok {
				return name, true
			}
		}
	case reflect.Struct:
		if v.Type() == identifierType {
			id, ok := v.Interface().(ast.Identifier)
			if !ok {
				return "", false
			}
			if _, bad := forbiddenIdentifiers[id.Name.String()]; bad {
				return id.Name.String(), true
			}
			return "", false
		}
		// Object-literal keys and quoted member accesses are represented as
		// StringLiteral nodes rather than identifiers. They are property names
		// too, so screen them explicitly; only constant string literals in key
		// position are inspected, not strings used as values.
		if name, ok := forbiddenPropertyKey(v); ok {
			return name, true
		}
		if v.Type().PkgPath() != astPkgPath {
			return "", false
		}
		for i := 0; i < v.NumField(); i++ {
			f := v.Field(i)
			if !f.CanInterface() {
				continue
			}
			if name, ok := findForbidden(f, depth+1); ok {
				return name, true
			}
		}
	}
	return "", false
}
