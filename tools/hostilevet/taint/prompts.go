package taint

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/ast/inspector"
)

// checkPrompts refuses an agent's instructions that something could choose while the binary runs:
// a text given to agent.ParsePrompt that is not constant, a call to agent.LoadPrompt inside a
// function, and either function kept as a value, whose arguments cannot be seen. Tests may parse
// any prompt.
func checkPrompts(pass *analysis.Pass, root inspector.Cursor) {
	if pass.Pkg.Path() == agentPath {
		return
	}
	called := map[*ast.Ident]bool{}
	for cursor := range root.Preorder((*ast.CallExpr)(nil), (*ast.Ident)(nil)) {
		node := cursor.Node()
		if inTestFile(pass, node) {
			continue
		}
		switch node := node.(type) {
		case *ast.CallExpr:
			called[calleeIdent(node)] = true
			checkPrompt(pass, cursor, node)
		case *ast.Ident:
			if function, ok := pass.TypesInfo.Uses[node].(*types.Func); ok && !called[node] && makesPrompt(function) {
				pass.Reportf(node.Pos(), "agent.%s is called, not kept as a value, so that nothing chooses a prompt while the binary runs", function.Name())
			}
		}
	}
}

func checkPrompt(pass *analysis.Pass, cursor inspector.Cursor, call *ast.CallExpr) {
	function := calledFunction(pass, call)
	if function == nil || !makesPrompt(function) || len(call.Args) < 2 {
		return
	}
	switch function.Name() {
	case "ParsePrompt":
		if pass.TypesInfo.Types[call.Args[1]].Value == nil {
			pass.Reportf(call.Args[1].Pos(), "agent.ParsePrompt takes a constant text, so that nothing chooses a prompt while the binary runs: pass what varies as a prompt variable")
		}
	case "LoadPrompt":
		for range cursor.Enclosing((*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)) {
			pass.Reportf(call.Pos(), "agent.LoadPrompt is called where a package-level variable is declared, so that nothing chooses a prompt while the binary runs: declare the agent as one")
			break
		}
	}
}

func makesPrompt(function *types.Func) bool {
	name := function.FullName()
	return name == agentPath+".ParsePrompt" || name == agentPath+".LoadPrompt"
}
