package daemon_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/skills"
)

// TestSkillClassifiesEveryWorkforceCode: the shipped skill's "Read the
// result" classifies the workforce table and the codes found by emittedCodes
// as refusals or unknown outcomes (#219). Each command's refusal list, with what
// it inherits, is exactly the permitted set below, the hand-kept derivation
// of the codes answered before team changes or after confirmed prompt cleanup
// (Addendum 3; Addendum 7 for the Jev call before some of spawn's).
func TestSkillClassifiesEveryWorkforceCode(t *testing.T) {
	t.Parallel()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(page), "\n## Read the result\n")
	require.True(t, ok, "SKILL.md has no Read the result")
	section, _, _ = strings.Cut(section, "\n## ")
	var codesIn func(start string) map[string]bool
	codesIn = func(start string) map[string]bool {
		_, rest, _ := strings.Cut(section, start)
		rest, _, _ = strings.Cut(rest, "\n\n")
		rest, _, _ = strings.Cut(rest, "\n- ")
		in := map[string]bool{}
		for _, m := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(rest, -1) {
			in[m[1]] = true
		}
		for _, m := range regexp.MustCompile("those of `([a-z ]+)`").FindAllStringSubmatch(rest, -1) {
			maps.Copy(in, codesIn("\n- `"+m[1]+"`:"))
		}
		return in
	}
	every := []string{"daemon_unavailable", "unknown_op", "unsupported_version"}
	upCodes := []string{"unknown_project", "config_invalid", "bypasses_agentisan", "preflight_failed", "invalid_id", "unknown_role", "override_refused", "routing_blocked", "provider_mismatch"}
	permitted := map[string][]string{
		"team up":        upCodes,
		"worker spawn":   append(slices.Clone(upCodes), "unknown_group", "slot_cap", "provider_refused", "spawn_prompt"),
		"worker retire":  {"bad_request", "config_invalid", "bypasses_agentisan", "unknown_worker", "not_a_worker", "handoff_timeout"},
		"message status": {"message_unavailable", "bad_request", "caller_unverified", "unknown_sender", "herdr_failed", "herdr_gone", "config_invalid", "bypasses_agentisan"},
		"send":           {"message_id_conflict", "bad_request", "too_large", "caller_unverified", "unknown_sender", "unknown_recipient", "herdr_failed", "herdr_gone", "config_invalid", "bypasses_agentisan"},
	}
	codes := emittedCodes(t)
	assert.Subset(t, codes, every)
	guide := strings.Join(strings.Fields(string(page)), " ")
	assert.Contains(t, guide, "Only the user answers the prompt.")
	assert.Contains(t, guide, "Pass them the steps in the message and wait for their confirmation before spawning again.")
	assert.Contains(t, guide, "A prompt named in `spawn_failed` still means an unknown outcome.")
	assert.Contains(t, codesIn("Every other code is an unknown outcome"), "spawn_failed")
	classified := codesIn("Every other code is an unknown outcome")
	for command, refusals := range permitted {
		refused := codesIn("\n- `" + command + "`:")
		maps.Copy(refused, codesIn("\n- every command:"))
		maps.Copy(classified, refused)
		assert.ElementsMatch(t, append(slices.Clone(every), refusals...), slices.Collect(maps.Keys(refused)), "%s's refusals", command)
		assert.Subset(t, codes, refusals, "%s: a refusal the binary does not answer", command)
	}
	for _, code := range codes {
		assert.True(t, classified[code], "%s is neither a refusal nor an unknown outcome", code)
	}
}

// emittedCodes checks mapper entry addresses and table sentinel results
// in the workforceOps fixture. It also scans refuse/refuseWith arguments,
// workforceCode/refusalOf returns and Code/code keys by spelling. It trusts
// the forwards below and does not trace aliases, later wiring or wire data.
func emittedCodes(t *testing.T) []string {
	t.Helper()
	emitters := map[string]int{"refuse": 0, "refuseWith": 1}
	var codes []string
	rows := daemon.WorkforceCodeRows()
	mappers := daemon.WorkforceCodeMappers()
	require.NotEmpty(t, mappers)
	for name, mapper := range mappers {
		require.NotNil(t, mapper, name)
		assert.Equal(t, reflect.ValueOf(daemon.WorkforceCode).Pointer(), reflect.ValueOf(mapper).Pointer(), "%s mapper entry", name)
		for _, row := range rows {
			assert.Equal(t, row.Code, mapper(row.Err), "%s sentinel %v", name, row.Err)
		}
	}
	for _, row := range rows {
		codes = append(codes, row.Code)
	}
	fs := token.NewFileSet()
	for dir, name := range map[string]string{".": "daemon", "../cli": "cli"} {
		pkgs, err := parser.ParseDir(fs, dir, func(f os.FileInfo) bool {
			return !strings.HasSuffix(f.Name(), "_test.go")
		}, 0)
		require.NoError(t, err)
		require.Contains(t, pkgs, name)
		// Count possible bindings across all files and scopes, even mutually
		// exclusive builds. Conservatively count uses in binding positions too.
		bindings := map[string][]*ast.Ident{}
		for _, src := range pkgs[name].Files {
			ast.PreorderStack(src, nil, func(n ast.Node, stack []ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					switch stack[len(stack)-1].(type) {
					case *ast.ImportSpec:
						require.NotEqual(t, ".", id.Name, "dot import at %s", fs.Position(id.Pos()))
					case *ast.ValueSpec, *ast.Field, *ast.AssignStmt, *ast.RangeStmt:
						bindings[id.Name] = append(bindings[id.Name], id)
					}
				}
				return true
			})
		}
		for _, src := range pkgs[name].Files {
			fn := ""
			ast.PreorderStack(src, nil, func(n ast.Node, stack []ast.Node) bool {
				var code ast.Expr
				switch x := n.(type) {
				case *ast.FuncDecl:
					fn = x.Name.Name
				case *ast.Ident:
					index, emitter := emitters[x.Name]
					if !emitter || len(stack) == 2 { // declaration
						return true
					}
					call, ok := stack[len(stack)-1].(*ast.CallExpr)
					require.True(t, ok && call.Fun == x, "%s: indirect %s", fs.Position(x.Pos()), x)
					code = call.Args[index]
				case *ast.ReturnStmt:
					if fn != "workforceCode" && fn != "refusalOf" {
						return true
					}
					require.NotEmpty(t, x.Results)
					code = x.Results[0]
				case *ast.CompositeLit:
					switch types.ExprString(x.Type) {
					case "errorBody", "envelopeError", "RequestError", "daemon.RequestError":
						require.Len(t, x.Elts, 2)
						require.IsType(t, &ast.KeyValueExpr{}, x.Elts[0], "%s", fs.Position(x.Pos()))
					}
				case *ast.KeyValueExpr:
					switch types.ExprString(x.Key) {
					case "Code", "code":
						code = x.Value
					}
				case *ast.AssignStmt:
					for _, lhs := range x.Lhs {
						name := types.ExprString(lhs)
						if (name == "code" && (fn == "refuse" || fn == "refuseWith")) || (fn == "refusalOf" && name == "c") || strings.HasSuffix(name, ".Code") || strings.HasSuffix(name, ".code") {
							require.Len(t, x.Rhs, 1)
							code = x.Rhs[0]
						}
					}
				}
				if code == nil {
					return true
				}
				switch fn + ":" + types.ExprString(code) {
				case "ops:boardCode", "noticeOps:noticeCode", "refusalOf:code(err)", "workforceOps:workforceCode",
					"runOpThen:refused.Code", "refuseWith:code", "refuse:code", "callWith:resp.Error.Code",
					"dispatch:backCode(err)", "dispatch:snapshotCode(err)",
					"run:refusalOf(ctx, name, budget, o.code, err)", "workforceCode:c.code":
					return true
				case "refusalOf:c":
					require.IsType(t, &ast.AssignStmt{}, code.(*ast.Ident).Obj.Decl)
					return true
				}
				codes = append(codes, literalCode(t, fs, bindings, code))
				return true
			})
		}
	}
	return codes
}

// Accept a string literal or one unambiguous, explicitly initialized constant.
func literalCode(t *testing.T, fs *token.FileSet, bindings map[string][]*ast.Ident, code ast.Expr) string {
	t.Helper()
	if id, ok := code.(*ast.Ident); ok {
		candidates := bindings[id.Name]
		require.Len(t, candidates, 1, "%s: unreadable code %s", fs.Position(id.Pos()), id)
		obj := candidates[0].Obj
		require.True(t, obj != nil && obj.Kind == ast.Con, "%s: unreadable code %s", fs.Position(id.Pos()), id)
		decl := obj.Decl.(*ast.ValueSpec)
		require.True(t, len(decl.Names) == 1 && decl.Names[0] == candidates[0] && len(decl.Values) == 1,
			"%s: unreadable code %s", fs.Position(id.Pos()), id)
		code = decl.Values[0]
	}
	value, err := strconv.Unquote(types.ExprString(code))
	require.NoError(t, err, "%s: unreadable code %s", fs.Position(code.Pos()), types.ExprString(code))
	return value
}
