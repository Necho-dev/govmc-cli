package mcp

import (
	"context"
	"crypto/rand"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
)

const vmDeleteTool = "esxi_vm_delete"
const vmDeleteConfirmationTTL = 5 * time.Minute

type vmDeleteRequest struct {
	id, token string
	confirm   bool
}

type vmDeleteConfirmation struct {
	profile, endpoint string
	plan              esxi.VMDeletePlan
	expires           time.Time
}

type vmDeleteConfirmations struct {
	mu      sync.Mutex
	pending map[string]vmDeleteConfirmation
}

type vmDeleteContextKey struct{}

func WithVMDeleteConfirmations(ctx context.Context) context.Context {
	return context.WithValue(ctx, vmDeleteContextKey{}, &vmDeleteConfirmations{
		pending: make(map[string]vmDeleteConfirmation),
	})
}

func vmDeleteToolSchema() map[string]any {
	return map[string]any{
		"name": vmDeleteTool,
		"description": "Permanently delete a powered-off VM and its datastore files. Both calls require readwrite. " +
			"First call with id only for preview. Show the preview to the user and obtain explicit approval. " +
			"Then call with the returned id, confirmationToken, and confirm=true within five minutes.",
		"inputSchema": map[string]any{
			"type": "object", "required": []string{"id"}, "additionalProperties": false,
			"properties": map[string]any{
				"id":                map[string]any{"type": "string", "description": "VM name or ID for preview; use the returned VM ID to execute"},
				"confirm":           map[string]any{"type": "boolean"},
				"confirmationToken": map[string]any{"type": "string"},
			},
		},
	}
}

func parseVMDelete(args map[string]any) (vmDeleteRequest, error) {
	req := vmDeleteRequest{id: strings.TrimSpace(str(args, "id"))}
	if req.id == "" {
		return req, fmt.Errorf("VM id is required")
	}
	if value, exists := args["confirm"]; exists {
		var ok bool
		req.confirm, ok = value.(bool)
		if !ok {
			return req, fmt.Errorf("confirm must be a boolean")
		}
	}
	if value, exists := args["confirmationToken"]; exists {
		var ok bool
		req.token, ok = value.(string)
		if !ok || req.token == "" || !req.confirm {
			return req, fmt.Errorf("deletion requires both a preview confirmationToken and confirm=true")
		}
	}
	if req.confirm && req.token == "" {
		return req, fmt.Errorf("deletion requires a confirmationToken from a separate preview call")
	}
	return req, nil
}

func (s *vmDeleteConfirmations) issue(receipt vmDeleteConfirmation, now time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for token, pending := range s.pending {
		if !now.Before(pending.expires) {
			delete(s.pending, token)
		}
	}
	if len(s.pending) >= 128 {
		return "", fmt.Errorf("too many pending VM deletion confirmations; wait for one to expire")
	}
	token := rand.Text()
	s.pending[token] = receipt
	return token, nil
}

func (s *vmDeleteConfirmations) consume(req vmDeleteRequest, profile, endpoint string, now time.Time) (esxi.VMDeletePlan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, ok := s.pending[req.token]
	if !ok || !now.Before(pending.expires) ||
		pending.profile != profile || pending.endpoint != endpoint || pending.plan.ID != req.id {
		return esxi.VMDeletePlan{}, fmt.Errorf("confirmationToken is invalid, expired, already used, or belongs to a different target")
	}
	delete(s.pending, req.token)
	return pending.plan, nil
}

func callVMDelete(ctx context.Context, client *esxi.Client, profile string, req vmDeleteRequest) ([]map[string]any, bool) {
	confirmations, ok := ctx.Value(vmDeleteContextKey{}).(*vmDeleteConfirmations)
	if !ok {
		return text("VM deletion is only available in a configured MCP server session"), true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	endpoint := client.Endpoint()
	if !req.confirm {
		plan, err := client.PreviewVMDelete(ctx, req.id)
		if err != nil {
			return text(err.Error()), true
		}
		now := time.Now()
		expires := now.Add(vmDeleteConfirmationTTL)
		token, err := confirmations.issue(vmDeleteConfirmation{profile, endpoint, plan, expires}, now)
		if err != nil {
			return text(err.Error()), true
		}
		return text(asJSON(map[string]any{
			"stage": "preview", "profile": profile, "endpoint": endpoint, "vm": plan,
			"confirmationToken": token, "expiresAt": expires.UTC(),
			"impact": "Permanently deletes the VM and its datastore files.",
		})), false
	}
	plan, err := confirmations.consume(req, profile, endpoint, time.Now())
	if err != nil {
		return text(err.Error()), true
	}
	taskID, err := client.DeleteVM(ctx, req.id, plan)
	if err != nil {
		if taskID != "" {
			return text(asJSON(map[string]string{"taskId": taskID, "error": err.Error(),
				"hint": "Check the ESXi task and VM inventory before requesting a new preview."})), true
		}
		return text(err.Error()), true
	}
	return text(asJSON(map[string]string{"stage": "deleted", "id": plan.ID, "name": plan.Name, "taskId": taskID})), false
}
