// SPDX-License-Identifier: AGPL-3.0-only

package cmds

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"strconv"
	"strings"
)

func init() {
	Register(&Command{
		Name: "calc", Category: "Utilities", Summary: "Evaluate a basic arithmetic expression",
		Usage: "/calc <expression>", Examples: []string{"/calc (12 + 8) / 4"},
		Run: runCalc,
	})
}

func runCalc(_ context.Context, commandCtx *Ctx, args []string) error {
	expression := strings.TrimSpace(strings.Join(args, " "))
	value, err := evaluateExpression(expression)
	if err != nil {
		return commandCtx.Reply("Use /calc with a valid arithmetic expression.")
	}
	return commandCtx.Reply(strconv.FormatFloat(value, 'f', -1, 64))
}

func evaluateExpression(expression string) (float64, error) {
	if expression == "" || len(expression) > 256 {
		return 0, strconv.ErrSyntax
	}
	node, err := parser.ParseExpr(expression)
	if err != nil {
		return 0, err
	}
	value, err := evaluateNode(node)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > 1e100 {
		return 0, strconv.ErrRange
	}
	return value, nil
}

func evaluateNode(node ast.Expr) (float64, error) {
	switch expression := node.(type) {
	case *ast.BasicLit:
		if expression.Kind != token.INT && expression.Kind != token.FLOAT {
			return 0, strconv.ErrSyntax
		}
		return strconv.ParseFloat(expression.Value, 64)
	case *ast.ParenExpr:
		return evaluateNode(expression.X)
	case *ast.UnaryExpr:
		value, err := evaluateNode(expression.X)
		if err != nil {
			return 0, err
		}
		switch expression.Op {
		case token.ADD:
			return value, nil
		case token.SUB:
			return -value, nil
		default:
			return 0, strconv.ErrSyntax
		}
	case *ast.BinaryExpr:
		left, err := evaluateNode(expression.X)
		if err != nil {
			return 0, err
		}
		right, err := evaluateNode(expression.Y)
		if err != nil {
			return 0, err
		}
		switch expression.Op {
		case token.ADD:
			return left + right, nil
		case token.SUB:
			return left - right, nil
		case token.MUL:
			return left * right, nil
		case token.QUO:
			if right == 0 {
				return 0, strconv.ErrRange
			}
			return left / right, nil
		case token.REM:
			if right == 0 {
				return 0, strconv.ErrRange
			}
			return math.Mod(left, right), nil
		default:
			return 0, strconv.ErrSyntax
		}
	default:
		return 0, strconv.ErrSyntax
	}
}
