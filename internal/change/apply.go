package change

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type Target interface {
	ID() string
	Preflight(context.Context, NodePlan) error
	PreflightRollback(context.Context, NodePlan, string) error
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
	RolledBackNodes  []string          `json:"rolled_back_nodes,omitempty"`
	RollbackErrors   []string          `json:"rollback_errors,omitempty"`
}

type appliedNode struct {
	target Target
	plan   NodePlan
	backup string
}

const maxPlanAge = 24 * time.Hour

func Apply(ctx context.Context, plan Plan, confirmation string, targets []Target) (ApplyResult, error) {
	return ApplyWithRecorder(ctx, plan, confirmation, targets, nil)
}

type Recorder func(ApplyResult) error

func ApplyWithRecorder(ctx context.Context, plan Plan, confirmation string, targets []Target, recorder Recorder) (ApplyResult, error) {
	result := ApplyResult{PlanID: plan.PlanID, BackupTokens: make(map[string]string)}
	if confirmation != plan.PlanID {
		return result, fmt.Errorf("confirmation does not match plan ID")
	}
	if err := plan.Verify(); err != nil {
		return result, err
	}
	now := time.Now().UTC()
	if plan.CreatedAt.Before(now.Add(-maxPlanAge)) || plan.CreatedAt.After(now.Add(5*time.Minute)) {
		return result, fmt.Errorf("plan is expired or has a future timestamp")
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
	if err := recordResult(recorder, result); err != nil {
		return result, fmt.Errorf("persist apply intent: %w", err)
	}
	var applied []appliedNode
	for _, node := range plan.Nodes {
		target := targetByID[node.ID]
		if !hasAutomaticChanges(node) {
			continue
		}
		if err := target.Preflight(ctx, node); err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s final preflight: %w", node.ID, err), recorder)
		}
		backup, err := target.Backup(ctx, node.ManagedConfigPath)
		if err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s backup: %w", node.ID, err), recorder)
		}
		current := appliedNode{target: target, plan: node, backup: backup}
		current.plan.Before = beforeForChanges(node)
		applied = append(applied, current)
		result.BackupTokens[node.ID] = backup
		result.AppliedNodes = append(result.AppliedNodes, node.ID)
		if err := recordResult(recorder, result); err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("persist target %s backup: %w", node.ID, err), recorder)
		}
		managed := RenderManagedConfig(node)
		if managed != "" {
			if err := target.WriteManaged(ctx, node.ManagedConfigPath, managed); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s write managed config: %w", node.ID, err), recorder)
			}
			if err := target.ValidateManaged(ctx, node.ManagedConfigPath); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s validate managed config: %w", node.ID, err), recorder)
			}
		}
		for _, item := range node.Changes {
			if !item.AutoApply || !item.Dynamic {
				continue
			}
			if err := target.SetGlobal(ctx, item.Variable, item.After); err != nil {
				return rollback(ctx, result, applied, fmt.Errorf("target %s SET GLOBAL %s: %w", node.ID, item.Variable, err), recorder)
			}
		}
		if err := target.VerifyHealth(ctx); err != nil {
			return rollback(ctx, result, applied, fmt.Errorf("target %s health: %w", node.ID, err), recorder)
		}
	}
	if err := recordResult(recorder, result); err != nil {
		return rollback(ctx, result, applied, fmt.Errorf("persist apply completion: %w", err), recorder)
	}
	return result, nil
}

func recordResult(recorder Recorder, result ApplyResult) error {
	if recorder == nil {
		return nil
	}
	return recorder(result)
}

func beforeForChanges(node NodePlan) map[string]string {
	values := make(map[string]string)
	for _, item := range node.Changes {
		if item.AutoApply && item.Dynamic {
			values[item.Variable] = item.Before
		}
	}
	return values
}

func hasAutomaticChanges(node NodePlan) bool {
	for _, item := range node.Changes {
		if item.AutoApply {
			return true
		}
	}
	return false
}

func Rollback(ctx context.Context, plan Plan, previous ApplyResult, confirmation string, targets []Target) (ApplyResult, error) {
	return RollbackWithRecorder(ctx, plan, previous, confirmation, targets, nil)
}

func RollbackWithRecorder(ctx context.Context, plan Plan, previous ApplyResult, confirmation string, targets []Target, recorder Recorder) (ApplyResult, error) {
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
	rolledBack := make(map[string]struct{}, len(previous.RolledBackNodes))
	for _, id := range previous.RolledBackNodes {
		rolledBack[id] = struct{}{}
	}
	var preflightErrors []error
	seen := make(map[string]struct{}, len(previous.AppliedNodes))
	for _, id := range previous.AppliedNodes {
		if _, duplicate := seen[id]; duplicate {
			preflightErrors = append(preflightErrors, fmt.Errorf("duplicate applied node %s", id))
			continue
		}
		seen[id] = struct{}{}
		if _, done := rolledBack[id]; done {
			continue
		}
		target, node := targetByID[id], nodes[id]
		backup := previous.BackupTokens[id]
		if target == nil || node.ID == "" || backup == "" {
			preflightErrors = append(preflightErrors, fmt.Errorf("%s: rollback metadata or target is missing", id))
			continue
		}
		if err := target.PreflightRollback(ctx, node, backup); err != nil {
			preflightErrors = append(preflightErrors, fmt.Errorf("%s rollback preflight: %w", id, err))
		}
	}
	if len(rolledBack) != len(previous.RolledBackNodes) {
		preflightErrors = append(preflightErrors, fmt.Errorf("duplicate rolled-back node metadata"))
	}
	for id := range rolledBack {
		if _, applied := seen[id]; !applied {
			preflightErrors = append(preflightErrors, fmt.Errorf("rolled-back node %s was not applied", id))
		}
	}
	if len(preflightErrors) > 0 {
		return result, errors.Join(preflightErrors...)
	}
	result.RollbackComplete = false
	for index := len(previous.AppliedNodes) - 1; index >= 0; index-- {
		id := previous.AppliedNodes[index]
		if _, done := rolledBack[id]; done {
			continue
		}
		target, node := targetByID[id], nodes[id]
		backup := previous.BackupTokens[id]
		if err := target.PreflightRollback(ctx, node, backup); err != nil {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, fmt.Sprintf("%s final preflight: %v", id, err))
			continue
		}
		if err := target.Restore(ctx, backup, beforeForChanges(node)); err != nil {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, fmt.Sprintf("%s: %v", id, err))
			continue
		}
		result.RolledBackNodes = append(result.RolledBackNodes, id)
		rolledBack[id] = struct{}{}
		if err := recordResult(recorder, result); err != nil {
			result.RollbackComplete = false
			return result, fmt.Errorf("persist rollback progress for %s: %w", id, err)
		}
	}
	result.RollbackComplete = len(rolledBack) == len(seen) && len(result.RollbackErrors) == 0
	if err := recordResult(recorder, result); err != nil {
		result.RollbackComplete = false
		return result, fmt.Errorf("persist rollback completion: %w", err)
	}
	if !result.RollbackComplete {
		return result, fmt.Errorf("rollback incomplete: %s", strings.Join(result.RollbackErrors, "; "))
	}
	return result, nil
}

func rollback(ctx context.Context, result ApplyResult, applied []appliedNode, cause error, recorder Recorder) (ApplyResult, error) {
	result.RollbackComplete = true
	for index := len(applied) - 1; index >= 0; index-- {
		item := applied[index]
		if err := item.target.Restore(ctx, item.backup, item.plan.Before); err != nil {
			result.RollbackComplete = false
			result.RollbackErrors = append(result.RollbackErrors, fmt.Sprintf("%s: %v", item.plan.ID, err))
		} else {
			result.RolledBackNodes = append(result.RolledBackNodes, item.plan.ID)
		}
	}
	if err := recordResult(recorder, result); err != nil {
		cause = errors.Join(cause, fmt.Errorf("persist rollback result: %w", err))
	}
	return result, cause
}
