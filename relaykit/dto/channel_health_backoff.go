package dto

import (
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/vm"
)

func (p ChannelHealthPolicy) recoveryBackoffVariables(failedRounds int) map[string]any {
	variables := map[string]any{"failedRounds": failedRounds}
	if p.RecoveryScheduleFormula == "" {
		variables["initialDelay"] = float64(p.RecoveryDelaySeconds)
	}
	return variables
}

func (p ChannelHealthPolicy) compileScheduleFormula(failedRounds int) (*vm.Program, error) {
	program, err := compileRecoveryBackoff(p.RecoveryScheduleFormula, p.recoveryBackoffVariables(failedRounds))
	if err == nil && program == nil {
		return nil, errors.New("enter a recovery schedule formula")
	}
	return program, err
}

type recoveryFormulaSyntax struct{ invalid bool }

type recoveryCaseWhen struct{ invalid bool }

func (p *recoveryCaseWhen) Visit(node *ast.Node) {
	call, ok := (*node).(*ast.CallNode)
	if !ok {
		return
	}
	name, ok := call.Callee.(*ast.IdentifierNode)
	if !ok || name.Value != "caseWhen" {
		return
	}
	args := call.Arguments
	if len(args) < 3 || len(args)%2 == 0 {
		p.invalid = true
		return
	}
	result := args[len(args)-1]
	for i := len(args) - 3; i >= 0; i -= 2 {
		branch := &ast.ConditionalNode{Ternary: true, Cond: args[i], Exp1: args[i+1], Exp2: result}
		branch.SetLocation(args[i].Location())
		result = branch
	}
	ast.Patch(node, result)
}

func (s *recoveryFormulaSyntax) Visit(node *ast.Node) {
	switch n := (*node).(type) {
	case *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.IdentifierNode, *ast.ConditionalNode:
		return
	case *ast.UnaryNode:
		switch n.Operator {
		case "+", "-", "!", "not":
			return
		}
	case *ast.BinaryNode:
		switch n.Operator {
		case "+", "-", "*", "/", "%", "^", "**", "<", "<=", ">", ">=", "==", "!=", "&&", "||", "and", "or":
			return
		}
	case *ast.BuiltinNode:
		if (n.Name == "min" || n.Name == "max") && len(n.Arguments) == 2 {
			return
		}
	}
	s.invalid = true
}

func compileRecoveryBackoff(formula string, variables map[string]any) (*vm.Program, error) {
	formula = strings.TrimSpace(formula)
	if formula == "" {
		return nil, nil
	}
	if len(formula) > 1024 {
		return nil, errors.New("backoff formula must be at most 1024 bytes")
	}
	caseWhen := &recoveryCaseWhen{}
	program, err := expr.Compile(formula, expr.Env(variables), expr.AsFloat64(), expr.Patch(caseWhen),
		expr.DisableAllBuiltins(), expr.EnableBuiltin("min"), expr.EnableBuiltin("max"),
		expr.Optimize(false), expr.MaxNodes(128))
	if caseWhen.invalid {
		return nil, errors.New("caseWhen requires condition/value pairs followed by a default value")
	}
	if err != nil {
		return nil, fmt.Errorf("invalid backoff formula: %w", err)
	}
	root := program.Node()
	syntax := &recoveryFormulaSyntax{}
	ast.Walk(&root, syntax)
	if syntax.invalid {
		return nil, errors.New("backoff formula supports numbers, arithmetic, conditions, and min(a, b) or max(a, b)")
	}
	return program, nil
}

func (p ChannelHealthPolicy) evaluateRecoveryBackoff(program *vm.Program, failedRounds int) (int64, error) {
	result, err := expr.Run(program, p.recoveryBackoffVariables(failedRounds))
	seconds, numeric := result.(float64)
	if err != nil || !numeric || math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds < 0 {
		return 0, fmt.Errorf("backoff formula must return a non-negative finite number after %d failed round(s)", failedRounds)
	}
	if seconds == 0 {
		return 0, nil
	}
	if seconds > maxRecoveryDelaySeconds {
		return 0, fmt.Errorf("backoff formula exceeds the supported numeric range after %d failed round(s)", failedRounds)
	}
	return int64(math.Round(max(1, seconds))), nil
}

const recoveryBackoffValidationRounds = 6

// PreviewRecoveryBackoff validates the first six configured probe rounds.
func (p ChannelHealthPolicy) PreviewRecoveryBackoff() ([]int64, error) {
	return p.previewRecoveryBackoff(1, recoveryBackoffValidationRounds)
}

func (p ChannelHealthPolicy) PreviewRecoveryBackoffPage(startRound int) ([]int64, int, error) {
	const pageSize = 30
	if startRound < 1 || startRound > math.MaxInt-pageSize {
		return nil, 0, errors.New("invalid starting round")
	}
	delays, err := p.previewRecoveryBackoff(startRound, pageSize+1)
	if err != nil || len(delays) <= pageSize {
		return delays, 0, err
	}
	return delays[:pageSize], startRound + pageSize, nil
}

func (p ChannelHealthPolicy) previewRecoveryBackoff(startRound, limit int) ([]int64, error) {
	var program *vm.Program
	var err error
	if p.RecoveryScheduleFormula != "" {
		program, err = p.compileScheduleFormula(startRound - 1)
	} else {
		if err := p.validateLegacyRecoverySettings(); err != nil {
			return nil, err
		}
		program, err = compileRecoveryBackoff(p.RecoveryBackoffFormula, p.recoveryBackoffVariables(1))
		if p.RecoveryDelaySeconds == 0 {
			return nil, err
		}
		if p.RecoveryMaxAttempts > 0 {
			limit = min(limit, max(0, p.RecoveryMaxAttempts-startRound+1))
		}
	}
	if err != nil {
		return nil, err
	}
	delays := make([]int64, limit)
	for i := range delays {
		round := startRound + i
		delay, err := p.recoveryBackoffDelay(program, round-1)
		if err != nil && (p.RecoveryScheduleFormula != "" || round <= recoveryBackoffValidationRounds) {
			return delays[:i], err
		}
		if delay == 0 {
			return delays[:i], nil
		}
		delays[i] = delay
	}
	return delays, nil
}

func (p ChannelHealthPolicy) recoveryBackoffDelay(program *vm.Program, failedRounds int) (int64, error) {
	if p.RecoveryScheduleFormula != "" {
		return p.evaluateRecoveryBackoff(program, failedRounds)
	}
	if failedRounds == 0 {
		return int64(p.RecoveryDelaySeconds), nil
	}
	if program == nil {
		return p.multiplierDelaySeconds(failedRounds), nil
	}
	delay, err := p.evaluateRecoveryBackoff(program, failedRounds)
	if err != nil {
		return p.multiplierDelaySeconds(failedRounds), err
	}
	return delay, nil
}
