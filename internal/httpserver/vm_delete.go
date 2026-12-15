package httpserver

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Necho-dev/govmc-cli/internal/esxi"
)

const vmDeleteConfirmationTTL = 5 * time.Minute

type vmDeleteConfirmation struct {
	profile, endpoint string
	plan              esxi.VMDeletePlan
	expires           time.Time
}

func (s *Server) issueVMDeleteConfirmation(receipt vmDeleteConfirmation, now time.Time) (string, error) {
	s.deleteMu.Lock()
	defer s.deleteMu.Unlock()
	if s.deletePending == nil {
		s.deletePending = make(map[string]vmDeleteConfirmation)
	}
	for token, pending := range s.deletePending {
		if !now.Before(pending.expires) {
			delete(s.deletePending, token)
		}
	}
	if len(s.deletePending) >= 128 {
		return "", esxi.ErrBad("too many pending VM deletion confirmations; wait for one to expire")
	}
	token := rand.Text()
	s.deletePending[token] = receipt
	return token, nil
}

func (s *Server) consumeVMDeleteConfirmation(token, profile, endpoint, id string, now time.Time) (esxi.VMDeletePlan, error) {
	s.deleteMu.Lock()
	defer s.deleteMu.Unlock()
	pending, ok := s.deletePending[token]
	if !ok || !now.Before(pending.expires) ||
		pending.profile != profile || pending.endpoint != endpoint || pending.plan.ID != id {
		return esxi.VMDeletePlan{}, &esxi.Error{
			Status:  http.StatusConflict,
			Code:    "conflict",
			Message: "confirmationToken is invalid, expired, already used, or belongs to a different target",
		}
	}
	delete(s.deletePending, token)
	return pending.plan, nil
}

func (s *Server) handleVMDelete(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		DryRun            *bool  `json:"dryRun"`
		Confirm           bool   `json:"confirm"`
		ConfirmationToken string `json:"confirmationToken"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			return esxi.ErrBad("invalid VM delete request")
		}
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		return esxi.ErrBad("VM id is required")
	}
	ctx, cancel := s.ctx(r)
	defer cancel()

	endpoint := s.ESXi.Endpoint()
	isDryRun := body.DryRun != nil && *body.DryRun
	isConfirmed := !isDryRun && confirmed(r, body.Confirm)

	if !isConfirmed {
		if body.ConfirmationToken != "" && !isDryRun {
			return esxi.ErrBad("deletion requires both a preview confirmationToken and confirm=true")
		}
		plan, err := s.ESXi.PreviewVMDelete(ctx, id)
		if err != nil {
			return err
		}
		now := time.Now()
		expires := now.Add(vmDeleteConfirmationTTL)
		token, err := s.issueVMDeleteConfirmation(vmDeleteConfirmation{
			profile:  s.ProfileName,
			endpoint: endpoint,
			plan:     plan,
			expires:  expires,
		}, now)
		if err != nil {
			return err
		}
		return writeJSON(w, map[string]any{
			"stage":             "preview",
			"profile":           s.ProfileName,
			"endpoint":          endpoint,
			"vm":                plan,
			"confirmationToken": token,
			"expiresAt":         expires.UTC(),
			"impact":            "Permanently deletes the VM and its datastore files.",
		})
	}

	token := strings.TrimSpace(body.ConfirmationToken)
	if token == "" {
		return esxi.ErrBad("deletion requires a confirmationToken from a separate preview call")
	}
	plan, err := s.consumeVMDeleteConfirmation(token, s.ProfileName, endpoint, id, time.Now())
	if err != nil {
		return err
	}
	taskID, err := s.ESXi.DeleteVM(ctx, plan.ID, plan)
	if err != nil {
		return err
	}
	return writeJSON(w, map[string]string{
		"stage":  "deleted",
		"id":     plan.ID,
		"name":   plan.Name,
		"taskId": taskID,
	})
}
