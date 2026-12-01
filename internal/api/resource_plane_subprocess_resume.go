package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/transaction"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadcontroller"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

const maxResourcePlaneSubprocessResumeRequestBytes = 4096
const maxResourcePlaneSubprocessResumeResponseBytes = 12 << 20

var subprocessResumeDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func postResourcePlaneSubprocessResume(pool transaction.Beginner, resolveKey ResourcePlaneSubprocessHandoffKeyResolver,
	checkpoints workloadagentcore.CheckpointStore, snapshots workloadagentcore.SubprocessSnapshotStore) echo.HandlerFunc {
	return func(c *echo.Context) error {
		planeID := domain.ResourcePlaneID(c.Param("resource_plane_id"))
		if planeID == "" || pool == nil || resolveKey == nil || checkpoints == nil || snapshots == nil {
			return echo.NewHTTPError(http.StatusUnauthorized, "invalid Resource Plane credentials")
		}
		contentType := strings.ToLower(strings.TrimSpace(c.Request().Header.Get("Content-Type")))
		if contentType != "application/json" && !strings.HasPrefix(contentType, "application/json;") {
			return echo.NewHTTPError(http.StatusUnsupportedMediaType, "Subprocess resume lookup must be application/json")
		}
		body, err := io.ReadAll(http.MaxBytesReader(c.Response(), c.Request().Body, maxResourcePlaneSubprocessResumeRequestBytes))
		if err != nil || len(body) == 0 {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid Subprocess resume lookup")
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
		var lookup workloadcontroller.SubprocessResumeLookupRequest
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&lookup) != nil || decoder.Decode(new(any)) != io.EOF || lookup.SchemaVersion != 1 ||
			lookup.ResourcePlaneID != planeID || !workloadArtifactAccessID.MatchString(lookup.TenantID) ||
			!workloadArtifactAccessID.MatchString(lookup.RunID) || !workloadArtifactAccessID.MatchString(lookup.AttemptID) ||
			!workloadArtifactAccessID.MatchString(lookup.IdempotencyToken) || lookup.Generation < 2 ||
			lookup.Subprocess.Type != "speckit" || lookup.Subprocess.Version != "1" ||
			!workloadCommitSHA.MatchString(lookup.CommitSHA) || !subprocessResumeDigestPattern.MatchString(lookup.SourceSHA256) {
			return echo.NewHTTPError(http.StatusBadRequest, "invalid Subprocess resume lookup")
		}
		base := workloadagentcore.SubprocessInvocationRequest{Mode: workloadagentcore.SubprocessInvocationStart,
			Command: workloadjournal.Command{TenantID: lookup.TenantID, WorkloadRunID: lookup.RunID, AttemptID: lookup.AttemptID,
				Generation: lookup.Generation, ResourcePlaneID: string(planeID), IdempotencyToken: lookup.IdempotencyToken},
			Subprocess: lookup.Subprocess, CommitSHA: lookup.CommitSHA, SourceSHA256: lookup.SourceSHA256}
		broker := &workloadcontroller.DSQLSubprocessResumeBroker{Pool: pool, Checkpoints: checkpoints, Snapshots: snapshots}
		material, err := broker.ResolveApprovedSubprocessResume(c.Request().Context(), base)
		if err != nil {
			return c.JSON(http.StatusConflict, errorResponse{Error: errorBody{Code: "subprocess_resume_unavailable", Message: "Approved Subprocess resume state is unavailable"}})
		}
		responseBody, err := json.Marshal(workloadcontroller.SubprocessResumeLookupResponse{SchemaVersion: 1, Material: material})
		if err != nil || len(responseBody) == 0 || len(responseBody) > maxResourcePlaneSubprocessResumeResponseBytes {
			return c.JSON(http.StatusServiceUnavailable, errorResponse{Error: errorBody{Code: "subprocess_resume_unavailable", Message: "Approved Subprocess resume state is unavailable"}})
		}
		c.Response().Header().Set("Cache-Control", "no-store")
		return c.Blob(http.StatusOK, echo.MIMEApplicationJSON, responseBody)
	}
}
