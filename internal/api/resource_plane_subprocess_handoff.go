package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/idgen"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/store/workloads"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadcontroller"
)

const maxResourcePlaneSubprocessHandoffBytes = 2 << 20

// ResourcePlaneSubprocessHandoffKeyResolver returns the dedicated HMAC key
// used to authenticate immutable subprocess handoffs from one Resource Plane.
type ResourcePlaneSubprocessHandoffKeyResolver func(context.Context, domain.ResourcePlaneID) ([]byte, error)

type resourcePlaneSubprocessHandoffResponse struct {
	Accepted bool                    `json:"accepted"`
	State    domain.WorkloadRunState `json:"state"`
	Revision int64                   `json:"revision"`
}

func putResourcePlaneSubprocessHandoff(pool transaction.Beginner, resolveKey ResourcePlaneSubprocessHandoffKeyResolver,
	checkpoints workloadagentcore.CheckpointStore, snapshots workloadagentcore.SubprocessSnapshotStore) echo.HandlerFunc {
	return func(c *echo.Context) error {
		planeID := domain.ResourcePlaneID(c.Param("resource_plane_id"))
		if planeID == "" || pool == nil || resolveKey == nil || checkpoints == nil || snapshots == nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		contentType := strings.ToLower(strings.TrimSpace(c.Request().Header.Get("Content-Type")))
		if contentType != "application/json" && !strings.HasPrefix(contentType, "application/json;") {
			return echo.NewHTTPError(http.StatusUnsupportedMediaType, "Subprocess handoff must be application/json")
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, maxResourcePlaneSubprocessHandoffBytes))
		if err != nil || len(body) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid Subprocess handoff")
		}
		reportID := c.Request().Header.Get(healthReportIDHeader)
		timestampText := c.Request().Header.Get(healthReportTimestampHeader)
		timestamp, err := strconv.ParseInt(timestampText, 10, 64)
		if err != nil || !workloadSpecRequestIDPattern.MatchString(reportID) {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		now := time.Now().UTC()
		requestTime := time.Unix(timestamp, 0).UTC()
		if requestTime.Before(now.Add(-5*time.Minute)) || requestTime.After(now.Add(30*time.Second)) {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		keyCtx, cancelKey := context.WithTimeout(c.Request().Context(), 2*time.Second)
		key, err := resolveKey(keyCtx, planeID)
		cancelKey()
		if err != nil || len(key) < 32 {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		now = time.Now().UTC()
		requestTime = time.Unix(timestamp, 0).UTC()
		if requestTime.Before(now.Add(-5*time.Minute)) || requestTime.After(now.Add(30*time.Second)) ||
			!validResourcePlaneHealthSignature(key, c.Request().Method, c.Request().URL.EscapedPath(), timestampText, reportID, body,
				c.Request().Header.Get(healthReportSignatureHeader)) {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		var handoff workloadcontroller.SubprocessHandoff
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&handoff) != nil || decoder.Decode(new(any)) != io.EOF ||
			!validResourcePlaneSubprocessHandoff(handoff, planeID) {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid Subprocess handoff")
		}
		// A handoff may have been adopted even if the Resource Plane lost the
		// HTTP response. Accept an exact replay so its journal can durably move
		// from handoff_pending to waiting_approval without repeating adoption.
		replayedRun, replayErr := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (domain.WorkloadRun, error) {
			return workloads.Get(ctx, tx, domain.TenantID(handoff.Attempt.TenantID), domain.WorkloadRunID(handoff.Attempt.RunID))
		})
		if errors.Is(replayErr, workloads.ErrNotFound) {
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Subprocess handoff not found"}})
		}
		if replayErr != nil {
			return databaseUnavailable(c)
		}
		if replayedRun.State == domain.WorkloadWaitingApproval {
			if exactSubprocessHandoffReplay(replayedRun, handoff) {
				return c.JSON(http.StatusAccepted, resourcePlaneSubprocessHandoffResponse{Accepted: true,
					State: domain.WorkloadWaitingApproval, Revision: replayedRun.Revision})
			}
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "handoff_conflict", Message: "Subprocess handoff was already adopted differently"}})
		}
		owner, err := idgen.New("ckpt_lease_")
		if err != nil {
			return databaseUnavailable(c)
		}
		tenantID := domain.TenantID(handoff.Attempt.TenantID)
		runID := domain.WorkloadRunID(handoff.Attempt.RunID)
		claim, err := transaction.Within(c.Request().Context(), pool, transaction.DefaultPolicy(), func(ctx context.Context, tx pgx.Tx) (workloads.PausedProcessAdoption, error) {
			run, err := workloads.Get(ctx, tx, tenantID, runID)
			if err != nil || run.Kind != domain.WorkloadAgent || run.SubprocessType != "speckit" || run.SubprocessVersion != "1" ||
				run.ResourcePlaneID != planeID || run.CommitSHA != handoff.Manifest.CommitSHA ||
				run.DesiredState != domain.WorkloadDesiredRunning || run.State != domain.WorkloadRunning {
				return workloads.PausedProcessAdoption{}, workloads.ErrNotFound
			}
			revision, err := workloads.ClaimCheckpointLease(ctx, tx, tenantID, runID, handoff.Attempt.AttemptID, owner,
				handoff.Attempt.Generation, run.Revision, now, 5*time.Minute)
			if err != nil {
				return workloads.PausedProcessAdoption{}, err
			}
			return workloads.PausedProcessAdoption{Checkpoint: workloads.CheckpointAdoption{TenantID: tenantID, RunID: runID,
				Revision: revision, AttemptID: handoff.Attempt.AttemptID, Generation: handoff.Attempt.Generation,
				LeaseOwner: owner, SubprocessType: "speckit", SubprocessVersion: "1", Now: now},
				SnapshotRevision: handoff.Snapshot.Revision}, nil
		})
		if errors.Is(err, workloads.ErrNotFound) {
			return c.JSON(http.StatusNotFound, errorResponse{Error: errorBody{Code: "not_found", Message: "Subprocess handoff not found"}})
		}
		if errors.Is(err, workloads.ErrCheckpointConflict) {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "handoff_conflict", Message: "Subprocess handoff is stale"}})
		}
		if err != nil {
			return databaseUnavailable(c)
		}
		adopter := &workloadcontroller.PausedProcessCheckpointAdopter{Pool: pool, Checkpoints: checkpoints, Snapshots: snapshots}
		if err := adopter.AdoptHandoff(c.Request().Context(), handoff, claim); err != nil {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "handoff_conflict", Message: "Subprocess handoff could not be adopted"}})
		}
		return c.JSON(http.StatusAccepted, resourcePlaneSubprocessHandoffResponse{Accepted: true,
			State: domain.WorkloadWaitingApproval, Revision: claim.Checkpoint.Revision + 2})
	}
}

func exactSubprocessHandoffReplay(run domain.WorkloadRun, handoff workloadcontroller.SubprocessHandoff) bool {
	checkpointJSON, checkpointErr := handoff.Checkpoint.JSON()
	snapshotJSON, snapshotErr := json.Marshal(handoff.SnapshotRef)
	return checkpointErr == nil && snapshotErr == nil && run.State == domain.WorkloadWaitingApproval && run.Kind == domain.WorkloadAgent &&
		run.SubprocessType == "speckit" && run.CheckpointRef == string(checkpointJSON) && run.SubprocessStateRef == string(snapshotJSON) &&
		run.CheckpointAttemptID == handoff.Attempt.AttemptID && run.CheckpointGeneration == handoff.Attempt.Generation &&
		run.SubprocessStateAttemptID == handoff.Attempt.AttemptID && run.SubprocessStateGeneration == handoff.Attempt.Generation &&
		run.SubprocessStateRevision == handoff.Snapshot.Revision
}

func validResourcePlaneSubprocessHandoff(handoff workloadcontroller.SubprocessHandoff, planeID domain.ResourcePlaneID) bool {
	snapshot := handoff.Snapshot
	_, manifestErr := handoff.Manifest.JSON()
	if handoff.Attempt.ResourcePlaneID != string(planeID) || snapshot.Validate() != nil || snapshot.State != workloadagentcore.ProcessWaiting ||
		snapshot.Approval == nil || snapshot.Subprocess.Type != "speckit" || snapshot.Subprocess.Version != "1" ||
		handoff.Attempt.TenantID != snapshot.TenantID || handoff.Attempt.RunID != snapshot.RunID ||
		handoff.Attempt.AttemptID != snapshot.AttemptID || handoff.Attempt.Generation != snapshot.Generation ||
		handoff.Attempt.CommitSHA != handoff.Manifest.CommitSHA || manifestErr != nil ||
		handoff.Manifest.TenantID != snapshot.TenantID || handoff.Manifest.RunID != snapshot.RunID ||
		handoff.Manifest.AttemptID != snapshot.AttemptID || handoff.Manifest.Generation != "generation-"+formatGeneration(snapshot.Generation) ||
		handoff.Manifest.Subprocess.Type != snapshot.Subprocess.Type || handoff.Manifest.Subprocess.Version != snapshot.Subprocess.Version ||
		handoff.Checkpoint.TenantID != snapshot.TenantID || handoff.Checkpoint.RunID != snapshot.RunID ||
		handoff.Checkpoint.AttemptID != snapshot.AttemptID || handoff.Checkpoint.Generation != handoff.Manifest.Generation ||
		handoff.SnapshotRef.TenantID != snapshot.TenantID || handoff.SnapshotRef.RunID != snapshot.RunID ||
		handoff.SnapshotRef.AttemptID != snapshot.AttemptID || handoff.SnapshotRef.Generation != snapshot.Generation ||
		handoff.SnapshotRef.Revision != snapshot.Revision || handoff.SnapshotRef.SubprocessType != snapshot.Subprocess.Type ||
		handoff.SnapshotRef.Validate() != nil {
		return false
	}
	checkpointDigest, err := handoff.Manifest.SHA256()
	if err != nil || checkpointDigest != handoff.Checkpoint.ManifestSHA256 {
		return false
	}
	snapshotDigest, err := snapshot.SHA256()
	return err == nil && snapshotDigest == handoff.SnapshotRef.SHA256
}

func formatGeneration(generation int64) string {
	if generation < 1 {
		return "invalid"
	}
	return fmt.Sprintf("%03d", generation)
}
