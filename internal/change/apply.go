package change

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type Target interface {
	ID() string
	Preflight(context.Context, NodePlan) error
	Backup(context.Context, string) (string, error)
	WriteManaged(context.Context, string, string) error
	ValidateManaged(context.Context, string) error
	SetGlobal(context.Context, string, string) error
	VerifyHealth(context.Context) error
	Restore(context.Context, string, map[string]string) error
}

type ApplyResult struct {
	PlanID           string            `json:"plan_id"`
	AppliedNodes     []string          `json:"applied_nodes"`
	BackupTokens     map[string]string `json:"backup_tokens,omitempty"`
	RollbackComplete bool              `json:"rollback_complete"`
	RollbackErrors   []string          `json:"rollback_errors,omitempty"`
}

type appliedNode struct {
	target Target
	plan   NodePlan
	backup string
}

func Apply(ctx context.Context, plan Plan, confirmation string, targets []Target) (ApplyResult, error) {
	result := ApplyResult{PlanID: plan.PlanID, BackupTokens: make(map[string]string)}
	if confirmation != plan.PlanID {
		return result, fmt.Errorf("confirmation does not match plan ID")
	}
	if err := plan.Verify(); err != nil {
		return result, err
	}
	targetByID := make(map[string]Target, len(targets))
	for _, target := range targets {
		targetByID[target.ID()] = target
	}
	var preflightErrors []error
	for _, node := range plan.Nodes {
		target := targetByID[node.ID]
		if target == nil {
			preflightErrors = append(preflightErrors, fmt.Errorf("target %s is missing", node.ID))
			continue
		}
		if err := target.Preflight(ctx, node); err != nil {
			preflightErrors = append(preflightErrors, fmt.Errorf("target %s preflight: %w", node.ID, err))
		}
	}
	if len(preflightErrors) > 0 {
		return result, errors.Join(preflightErrors...)
	}
	var applied []appliedNode
	for _, node := range plan.Nodes {
		target := targetByID[node.ID]
		if err := target.Preflight(ctx, node); err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s final preflight: %w", node.ID, err))
		}
		backup, err := target.Backup(ctx, node.ManagedConfigPath)
		if err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s backup: %w", node.ID, err))
		}
		current := appliedNode{target: target, plan: node, backup: backup}
		applied = append(applied, current)
		result.BackupTokens[node.ID] = backup
		managed := RenderManagedConfig(node)
		if managed != "" {
			if err := target.WriteManaged(ctx, node.ManagedConfigPath, managed); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s write managed config: %w", node.ID, err))
			}
			if err := target.ValidateManaged(ctx, node.ManagedConfigPath); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s validate managed config: %w", node.ID, err))
			}
		}
		for _, item := range node.Changes {
			if !item.AutoApply || !item.Dynamic {
				continue
			}
			if err := target.SetGlobal(ctx, item.Variable, item.After); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s SET GLOBAL %s: %w", node.ID, item.Variable, err))
			}
		}
		if err := target.VerifyHealth(ctx); err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s health: %w", node.ID, err))
		}
		result.AppliedNodes = append(result.AppliedNodes, node.ID)
	}
	return result, nil
}

func Rollback(ctx context.Context, plan Plan, previous ApplyResult, confirmation string, targets []Target) (ApplyResult, error) {
	result := previous
	result.RollbackComplete = false
	result.RollbackErrors = nil
	if confirmation != plan.PlanID || previous.PlanID != plan.PlanID {
		return result, fmt.Errorf("confirmation does not match plan ID")
	}
	if err := plan.Verify(); err != nil {
		return result, err
	}
	targetByID := make(map[string]Target, len(targets))
	for _, target := range targets {
		targetByID[target.ID()] = target
	}
	nodes := make(map[string]NodePlan, len(plan.Nodes))
	for _, node := range plan.Nodes {
		nodes[node.ID] = node
	}
	result.RollbackComplete = true
	for index := len(previous.AppliedNodes) - 1; index >= 0; index-- {
		id := previous.AppliedNodes[index]
		target, node := targetByID[id], nodes[id]
		backup := previous.BackupTokens[id]
		if target == nil || node.ID == "" || backup == "" {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, id+": rollback metadata or target is missing")
			continue
		}
		if err := target.Restore(ctx, backup, node.Before); err != nil {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, fmt.Sprintf("%s: %v", id, err))
		}
	}
	if !result.RollbackComplete {
		return result, fmt.Errorf("rollback incomplete: %s", strings.Join(result.RollbackErrors, "; "))
	}
	return result, nil
}

func rollback(ctx context.Context, result ApplyResult, applied []appliedNode, cause error) (ApplyResult, error) {
	result.RollbackComplete = true
	for index := len(applied) - 1; index >= 0; index-- {
		item := applied[index]
		if err := item.target.Restore(ctx, item.backup, item.plan.Before); err != nil {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, fmt.Sprintf("%s: %v", item.plan.ID, err))
		}
	}
	return result, cause
}
