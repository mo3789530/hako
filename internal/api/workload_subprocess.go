package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/authz"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

// WorkloadSubprocessStatus is the public progress projection. In particular,
// it deliberately excludes the opaque snapshot reference and all storage keys.
type WorkloadSubprocessStatus struct {
	TenantID      string                                 `json:"tenant_id"`
	WorkloadRunID string                                 `json:"workload_run_id"`
	Available     bool                                   `json:"available"`
	Subprocess    workloadagentcore.SubprocessStateSpec  `json:"subprocess"`
	State         string                                 `json:"state"`
	CurrentStep   string                                 `json:"current_step,omitempty"`
	Revision      int64                                  `json:"revision,omitempty"`
	Artifacts     []workloadagentcore.SubprocessArtifact `json:"artifacts,omitempty"`
	Approval      *workloadagentcore.SubprocessApproval  `json:"approval,omitempty"`
	ErrorCode     string                                 `json:"error_code,omitempty"`
	UpdatedAt     *time.Time                             `json:"updated_at,omitempty"`
}

func getWorkloadSubprocess(pool transaction.Beginner, snapshots workloadagentcore.SubprocessSnapshotStore) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		user, ok := HakoUserFromContext(c)
		if !ok || pool == nil {
			return databaseUnavailable(c)
		}
		tenantID := domain.TenantID(strings.TrimSpace(c.Param("tenant_id")))
		runID := domain.WorkloadRunID(strings.TrimSpace(c.Param("run_id")))
		if !workloadArtifactAccessID.MatchString(string(tenantID)) || !workloadArtifactAccessID.MatchString(string(runID)) {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_workload_run", Message: "Workload Run identity is invalid"}})
		}
		run, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			membership, err := authz.RequireTenantMembership(ctx, tx, user.ID, tenantID)
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			stored, err := workloads.Get(ctx, tx, tenantID, runID)
			if err != nil || stored.Kind != domain.WorkloadAgent ||
				(membership.Role != domain.TenantRoleOwner && membership.Role != domain.TenantRoleAdmin && stored.RequestedBy != user.ID) {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			return stored, nil
		})
		if errors.Is(err, authz.ErrTenantAccessDenied) || errors.Is(err, workloads.ErrNotFound) {
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Workload subprocess not found"}})
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		if run.SubprocessStateRef == "" {
			return c.JSON(http.StatusOK, WorkloadSubprocessStatus{TenantID: string(tenantID), WorkloadRunID: string(runID),
				Available: false, Subprocess: workloadagentcore.SubprocessStateSpec{Type: run.SubprocessType, Version: run.SubprocessVersion}, State: "unavailable"})
		}
		if snapshots == nil {
			return subprocessStateUnavailable(c)
		}
		ref, err := workloadagentcore.DecodeSubprocessSnapshotRef([]byte(run.SubprocessStateRef))
		if err != nil || ref.TenantID != string(tenantID) || ref.RunID != string(runID) || ref.AttemptID != run.SubprocessStateAttemptID ||
			ref.SubprocessType != run.SubprocessType || ref.Revision != run.SubprocessStateRevision || ref.Generation != run.SubprocessStateGeneration {
			return subprocessStateInvalid(c)
		}
		snapshot, err := snapshots.Load(c.Request().Context(), ref)
		if err != nil || validateSubprocessSnapshotForRun(snapshot, ref, run) != nil {
			return subprocessStateInvalid(c)
		}
		return c.JSON(http.StatusOK, subprocessStatusFromSnapshot(snapshot))
	}
}

type workloadSubprocessApprovalDecisionRequest struct {
	Decision         string `json:"decision"`
	ExpectedRevision int64  `json:"expected_revision"`
}

type workloadSubprocessApprovalDecisionResponse struct {
	State     domain.WorkloadRunState `json:"state"`
	Revision  int64                   `json:"revision"`
	Duplicate bool                    `json:"duplicate"`
}

func decideWorkloadSubprocessApproval(pool transaction.Beginner, snapshots workloadagentcore.SubprocessSnapshotStore) echo.HandlerFunc {
	return func(c *echo.Context) error {
		c.Response().Header().Set("Cache-Control", "no-store")
		user, ok := HakoUserFromContext(c)
		if !ok || pool == nil {
			return databaseUnavailable(c)
		}
		tenantID := domain.TenantID(strings.TrimSpace(c.Param("tenant_id")))
		runID := domain.WorkloadRunID(strings.TrimSpace(c.Param("run_id")))
		approvalID := strings.TrimSpace(c.Param("approval_id"))
		if !workloadArtifactAccessID.MatchString(string(tenantID)) || !workloadArtifactAccessID.MatchString(string(runID)) ||
			!workloadagentcore.ValidSubprocessApprovalID(approvalID) {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_approval", Message: "Approval identity is invalid"}})
		}
		var request workloadSubprocessApprovalDecisionRequest
		decoder := json.NewDecoder(http.MaxBytesReader(c.Response(), c.Request().Body, 4096))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF || request.ExpectedRevision < 1 ||
			(request.Decision != "approve" && request.Decision != "reject") {
			return c.JSON(http.StatusBadRequest, errorResponse{Error: errorBody{Code: "invalid_approval_decision", Message: "Approval decision is invalid"}})
		}
		if snapshots == nil {
			return subprocessStateUnavailable(c)
		}
		run, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			membership, err := authz.RequireTenantMembership(ctx, tx, user.ID, tenantID)
			if err != nil {
				return domain.WorkloadRun{}, err
			}
			if membership.Role != domain.TenantRoleOwner && membership.Role != domain.TenantRoleAdmin {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			stored, err := workloads.Get(ctx, tx, tenantID, runID)
			if err != nil || stored.Kind != domain.WorkloadAgent || stored.SubprocessType != "speckit" || stored.SubprocessStateRef == "" {
				return domain.WorkloadRun{}, workloads.ErrNotFound
			}
			return stored, nil
		})
		if errors.Is(err, authz.ErrTenantAccessDenied) || errors.Is(err, workloads.ErrNotFound) {
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Workload approval not found"}})
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		ref, err := workloadagentcore.DecodeSubprocessSnapshotRef([]byte(run.SubprocessStateRef))
		if err != nil || ref.TenantID != string(tenantID) || ref.RunID != string(runID) || ref.AttemptID != run.SubprocessStateAttemptID ||
			ref.SubprocessType != "speckit" || ref.Revision != run.SubprocessStateRevision || ref.Generation != run.SubprocessStateGeneration {
			return subprocessStateInvalid(c)
		}
		snapshot, err := snapshots.Load(c.Request().Context(), ref)
		if err != nil || validateSubprocessSnapshotForRun(snapshot, ref, run) != nil {
			return subprocessStateInvalid(c)
		}
		if snapshot.State != workloadagentcore.ProcessWaiting || snapshot.Approval == nil || snapshot.Approval.ID != approvalID ||
			snapshot.Approval.Revision != request.ExpectedRevision {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "approval_revision_conflict", Message: "Approval is stale or no longer pending"}})
		}
		now := time.Now().UTC()
		result, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (workloads.SubprocessApprovalDecisionResult, error) {
			membership, err := authz.RequireTenantMembership(ctx, tx, user.ID, tenantID)
			if err != nil || (membership.Role != domain.TenantRoleOwner && membership.Role != domain.TenantRoleAdmin) {
				return workloads.SubprocessApprovalDecisionResult{}, workloads.ErrNotFound
			}
			return workloads.DecideSubprocessApproval(ctx, tx, workloads.SubprocessApprovalDecisionInput{TenantID: tenantID, RunID: runID,
				ApprovalID: approvalID, SnapshotRevision: request.ExpectedRevision, SnapshotRef: run.SubprocessStateRef,
				SnapshotAttempt: ref.AttemptID, SnapshotGeneration: ref.Generation, RunRevision: run.Revision,
				Decision: request.Decision, ApproverUserID: user.ID, Now: now})
		})
		if errors.Is(err, authz.ErrTenantAccessDenied) || errors.Is(err, workloads.ErrNotFound) {
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Workload approval not found"}})
		}
		if errors.Is(err, workloads.ErrSubprocessApprovalConflict) || errors.Is(err, workloads.ErrTransitionConflict) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "approval_revision_conflict", Message: "Approval is stale or already decided differently"}})
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		return c.JSON(http.StatusOK, workloadSubprocessApprovalDecisionResponse{State: result.Run.State, Revision: result.Run.Revision, Duplicate: result.Duplicate})
	}
}

func validateSubprocessSnapshotForRun(snapshot workloadagentcore.SubprocessSnapshot, ref workloadagentcore.SubprocessSnapshotRef, run domain.WorkloadRun) error {
	if err := snapshot.Validate(); err != nil {
		return err
	}
	if snapshot.TenantID != ref.TenantID || snapshot.RunID != ref.RunID || snapshot.AttemptID != ref.AttemptID ||
		snapshot.Generation != ref.Generation || snapshot.Revision != ref.Revision || snapshot.Subprocess.Type != ref.SubprocessType ||
		snapshot.Subprocess.Type != run.SubprocessType || snapshot.Subprocess.Version != run.SubprocessVersion {
		return workloadagentcore.ErrSubprocessSnapshot
	}
	digest, err := snapshot.SHA256()
	if err != nil || digest != ref.SHA256 {
		return workloadagentcore.ErrSubprocessSnapshot
	}
	return nil
}

func subprocessStatusFromSnapshot(snapshot workloadagentcore.SubprocessSnapshot) WorkloadSubprocessStatus {
	updatedAt := snapshot.UpdatedAt
	return WorkloadSubprocessStatus{TenantID: snapshot.TenantID, WorkloadRunID: snapshot.RunID, Available: true,
		Subprocess: snapshot.Subprocess, State: string(snapshot.State), CurrentStep: snapshot.CurrentStep, Revision: snapshot.Revision,
		Artifacts: snapshot.Artifacts, Approval: snapshot.Approval, ErrorCode: snapshot.ErrorCode, UpdatedAt: &updatedAt}
}

func subprocessStateUnavailable(c *echo.Context) error {
	return c.JSON(http.StatusServiceUnavailable, errorResponse{Error: errorBody{Code: "subprocess_state_unavailable", Message: "Subprocess status is temporarily unavailable"}})
}

func subprocessStateInvalid(c *echo.Context) error {
	return c.JSON(http.StatusBadGateway, errorResponse{Error: errorBody{Code: "subprocess_state_invalid", Message: "Subprocess status could not be verified"}})
}
