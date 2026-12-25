package taint

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

const effectPath = "github.com/ivy/almanac/effect"

// writers are the methods of effect.Forge and effect.Tracker, each by the type of its last
// parameter, which says what it writes.
var writers = map[string]string{
	"Attest":  "Attest",
	"Push":    "Commit",
	"File":    "Issue",
	"Ask":     "Question",
	"Resolve": "Closing",
}

// trackerWriters are the writers effect.Tracker has.
var trackerWriters = []string{"File", "Ask", "Resolve"}

// appliers are the packages that may call a writer. Each is here for a reason, and adding one
// is a reviewed change.
var appliers = []string{
	// Applies what a run decided, from effects effect.Plan accepted.
	"github.com/ivy/almanac/runtime",
	// Has a workflow that writes while it gathers, to show a read-only almanac refuses it.
	"github.com/ivy/almanac/almanactest",
}

// checkWrites refuses reaching a Forge or Tracker method anywhere but in the runtime. A part
// that called Push for itself could push a patch no policy checked. A writer is known by its
// name and what it takes, so one behind another interface, or on package github's own types, is
// refused too. So is one whose type parameters could make it a writer, because where it is called
// does not show what they stand for. Tests may call one, to show what it does.
//
// A tracker can wrap another, to route work or to refuse some of it. In a package another module
// names with -hostilevet.wrappers, a tracker's own File, Ask and Resolve may call another
// tracker's: only the runtime calls the outer one, so what it is given is what a run decided.
func checkWrites(pass *analysis.Pass, root inspector.Cursor) {
	if slices.Contains(appliers, strings.TrimSuffix(pass.Pkg.Path(), "_test")) {
		return
	}
	for cursor := range root.Preorder((*ast.SelectorExpr)(nil)) {
		selector := cursor.Node().(*ast.SelectorExpr)
		method, ok := pass.TypesInfo.Uses[selector.Sel].(*types.Func)
		if ok && isWriter(method) && !inTestFile(pass, selector) && !passesOn(pass, cursor, method) {
			pass.Reportf(selector.Sel.Pos(), "only the runtime calls %s, so that what is written is what a run decided: decide an effect instead", method.Name())
		}
	}
}

// passesOn reports whether the use of a tracker's writer at cursor is a call inside one of the
// three methods of a tracker in a declared wrapper. Only the call is allowed: a method kept as a
// value could be called by something other than the runtime.
func passesOn(pass *analysis.Pass, cursor inspector.Cursor, method *types.Func) bool {
	if !declaredWrappers.has(pass.Pkg.Path()) || !slices.Contains(trackerWriters, method.Name()) {
		return false
	}
	if call, ok := cursor.Parent().Node().(*ast.CallExpr); !ok || call.Fun != cursor.Node() {
		return false
	}
	for outer := range cursor.Enclosing((*ast.FuncDecl)(nil)) {
		within, ok := pass.TypesInfo.Defs[outer.Node().(*ast.FuncDecl).Name].(*types.Func)
		return ok && slices.Contains(trackerWriters, within.Name()) && isWriter(within) && onTracker(within)
	}
	return false
}

// onTracker reports whether method's receiver is an effect.Tracker. The runtime is all that
// calls a tracker's methods, but a File on any other type is anybody's to call.
func onTracker(method *types.Func) bool {
	params := method.Signature().Params()
	last, ok := types.Unalias(params.At(params.Len() - 1).Type()).(*types.Named)
	if !ok || last.Obj().Pkg() == nil || last.Obj().Pkg().Path() != effectPath {
		return false
	}
	tracker, ok := last.Obj().Pkg().Scope().Lookup("Tracker").(*types.TypeName)
	if !ok {
		return false
	}
	iface, ok := tracker.Type().Underlying().(*types.Interface)
	if !ok {
		return false
	}
	receiver := method.Signature().Recv().Type()
	if _, pointer := types.Unalias(receiver).(*types.Pointer); !pointer {
		receiver = types.NewPointer(receiver)
	}
	return types.Implements(receiver, iface)
}

func isWriter(method *types.Func) bool {
	takes, ok := writers[method.Name()]
	if !ok || method.Signature().Recv() == nil {
		return false
	}
	params := method.Signature().Params()
	if params.Len() == 0 {
		return false
	}
	last := params.At(params.Len() - 1).Type()
	return isNamed(last, effectPath, takes) || isTypeParam(last) && couldTakeKey(params)
}

// couldTakeKey reports whether params could be a writer's: a context, a key and what it writes.
// A container's Push of one item could not.
func couldTakeKey(params *types.Tuple) bool {
	if params.Len() != 3 {
		return false
	}
	ctx, key := params.At(0).Type(), params.At(1).Type()
	return (isTypeParam(ctx) || isNamed(ctx, "context", "Context")) &&
		(isTypeParam(key) || types.Identical(key, types.Typ[types.String]))
}
