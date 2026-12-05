//go:build integration

package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/auth"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/testutil"
	"github.com/mo3789530/hako/internal/workloadartifactaccess"
)

func TestRepositoryTeamsScopeRunAndDiscoveryRoutes(t *testing.T) {
	ctx := t.Context()
	pool := testutil.NewIsolatedPostgres(t)
	if err := dsql.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		`INSERT INTO tenants (id,name,created_at) VALUES ('tenant_teams','Teams',now()),('tenant_else','Else',now())`,
		`INSERT INTO users (id,cognito_subject,email,created_at) VALUES ('usr_team_owner','team-owner','',now()),('usr_team_member','team-member','',now()),('usr_team_secondary','team-secondary','',now()),('usr_team_other','team-other','',now())`,
		`INSERT INTO tenant_members (tenant_id,user_id,role,joined_at) VALUES ('tenant_teams','usr_team_owner','owner',now()),('tenant_teams','usr_team_member','member',now()),('tenant_teams','usr_team_secondary','member',now()),('tenant_else','usr_team_other','owner',now())`,
		`INSERT INTO tenant_github_installations (tenant_id,installation_id,account_login,status,requested_by,requested_at,updated_at) VALUES ('tenant_teams',30,'acme','active','usr_team_owner',now(),now())`,
		`INSERT INTO github_app_installation_bindings (tenant_id,installation_id,bound_at) VALUES ('tenant_teams',30,now())`,
		`INSERT INTO tenant_github_repositories (tenant_id,installation_id,github_repository_id,owner_login,repository_name,default_branch,synchronized_at) VALUES ('tenant_teams',30,40,'acme','allowed','main',now()),('tenant_teams',30,41,'acme','hidden','main',now())`,
		`INSERT INTO resource_planes (id,provider,region,capabilities_json) VALUES ('rp_teams','aws','ap-northeast-1','["microvm"]')`,
		`INSERT INTO workspaces (id,tenant_id,owner_id,name,runtime_class,image,created_at,updated_at) VALUES ('ws_teams','tenant_teams','usr_team_member','team-workspace','standard','local',now(),now())`,
		`INSERT INTO workspace_status (workspace_id,desired_state,observed_state,updated_at) VALUES ('ws_teams','running','running',now())`,
		`INSERT INTO workspace_github_checkouts (tenant_id,workspace_id,installation_id,github_repository_id,owner_login,repository_name,default_branch,checkout_state,created_at,updated_at)
			VALUES ('tenant_teams','ws_teams',30,40,'acme','allowed','main','pending',now(),now())`,
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "tenant-api-key",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": "AQAB",
		}}})
	}))
	t.Cleanup(keys.Close)
	issuer := keys.URL + "/pool"
	verifier, err := auth.NewCognitoVerifier(auth.CognitoVerifierConfig{Issuer: issuer, ClientID: "hako-cli"})
	if err != nil {
		t.Fatal(err)
	}
	hmacKey := []byte(strings.Repeat("k", 32))
	handler := NewHandler(verifier, pool, WorkspaceCreateConfig{
		GitHubAppManagementEnabled: true, WorkloadRunsEnabled: true, RepositoryAuthorizationEnabled: true,
		ResourcePlaneWorkspaceSessionKeyResolver: func(context.Context, domain.ResourcePlaneID) ([]byte, error) {
			return append([]byte(nil), hmacKey...), nil
		},
	})
	owner := signTenantAPIToken(t, key, issuer, "team-owner", "openid hako/api")
	member := signTenantAPIToken(t, key, issuer, "team-member", "openid hako/api")
	secondary := signTenantAPIToken(t, key, issuer, "team-secondary", "openid hako/api")
	other := signTenantAPIToken(t, key, issuer, "team-other", "openid hako/api")
	const base = "/v1/tenants/tenant_teams"
	call := func(method, path, token, body string, want int) []byte {
		t.Helper()
		request := httptest.NewRequest(method, path, strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "team-run-test")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: status %d, want %d, response %s", method, path, response.Code, want, response.Body)
		}
		return response.Body.Bytes()
	}
	var team repositoryTeam
	if err := json.Unmarshal(call(http.MethodPost, base+"/teams", owner, `{"name":"Payments"}`, http.StatusCreated), &team); err != nil || team.ID == "" {
		t.Fatalf("create team: %+v, %v", team, err)
	}
	call(http.MethodPost, base+"/teams", owner, `{"name":"Payments"}`, http.StatusConflict)
	call(http.MethodGet, base+"/teams", member, "", http.StatusNotFound)
	call(http.MethodGet, base+"/teams", other, "", http.StatusNotFound)
	teamPath := base + "/teams/" + team.ID
	call(http.MethodPut, teamPath+"/members/usr_team_other", owner, "", http.StatusNotFound)
	memberPath := teamPath + "/members/usr_team_member"
	call(http.MethodPut, memberPath, owner, "", http.StatusNoContent)
	call(http.MethodGet, teamPath+"/members", owner, "", http.StatusOK)
	grantPath := teamPath + "/repositories/30/40"
	call(http.MethodPut, grantPath, owner, `{"role":"viewer"}`, http.StatusNoContent)
	call(http.MethodPut, grantPath, owner, `{"role":"viewer"}`, http.StatusNoContent)
	call(http.MethodGet, teamPath+"/repositories", owner, "", http.StatusOK)
	call(http.MethodPut, teamPath+"/repositories/31/40", owner, `{"role":"viewer"}`, http.StatusNotFound)
	call(http.MethodGet, base+"/github/installations", member, "", http.StatusOK)
	call(http.MethodGet, base+"/github/installations/30/repositories/40/previews", member, "", http.StatusOK)
	call(http.MethodGet, base+"/github/installations/30/repositories/41/previews", member, "", http.StatusNotFound)
	call(http.MethodGet, base+"/workspaces/ws_teams", member, "", http.StatusOK)
	repositories := string(call(http.MethodGet, base+"/github/installations/30/repositories", member, "", http.StatusOK))
	if !strings.Contains(repositories, `"repository_name":"allowed"`) || strings.Contains(repositories, `"repository_name":"hidden"`) {
		t.Fatalf("repository discovery returned %s", repositories)
	}
	var secondTeam repositoryTeam
	if err := json.Unmarshal(call(http.MethodPost, base+"/teams", owner, `{"name":"Infrastructure"}`, http.StatusCreated), &secondTeam); err != nil || secondTeam.ID == "" {
		t.Fatalf("create second team: %+v, %v", secondTeam, err)
	}
	secondPath := base + "/teams/" + secondTeam.ID
	call(http.MethodPut, secondPath+"/members/usr_team_secondary", owner, "", http.StatusNoContent)
	call(http.MethodPut, secondPath+"/repositories/30/41", owner, `{"role":"operator"}`, http.StatusNoContent)
	secondaryRepos := string(call(http.MethodGet, base+"/github/installations/30/repositories", secondary, "", http.StatusOK))
	if !strings.Contains(secondaryRepos, `"repository_name":"hidden"`) || strings.Contains(secondaryRepos, `"repository_name":"allowed"`) {
		t.Fatalf("second team repository discovery returned %s", secondaryRepos)
	}
	runBody := func(repo int) string {
		return fmt.Sprintf(`{"github_installation_id":30,"github_repository_id":%d,"commit_sha":"%s"}`, repo, strings.Repeat("a", 40))
	}
	runs := base + "/workload-runs"
	call(http.MethodPost, runs, member, runBody(40), http.StatusForbidden)
	call(http.MethodPost, runs, member, runBody(41), http.StatusNotFound)
	call(http.MethodPut, grantPath, owner, `{"role":"operator"}`, http.StatusNoContent)
	var run domain.WorkloadRun
	if err := json.Unmarshal(call(http.MethodPost, runs, member, runBody(40), http.StatusAccepted), &run); err != nil || run.ID == "" {
		t.Fatalf("create run: %+v, %v", run, err)
	}
	runPath := runs + "/" + string(run.ID)
	call(http.MethodGet, runPath, member, "", http.StatusOK)
	call(http.MethodGet, runPath, secondary, "", http.StatusNotFound)
	if _, err := pool.Exec(ctx, `UPDATE workload_runs SET resource_plane_id='rp_teams' WHERE id=$1`, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO workload_artifacts (id,tenant_id,workload_run_id,kind,storage_ref,size_bytes,sha256,redacted,expires_at,created_at)
		VALUES ('artifact_teams','tenant_teams',$1,'logs','s3://artifacts/teams/logs',10,$2,true,now()+interval '1 hour',now())`,
		run.ID, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	ticketPath := runPath + "/artifacts/artifact_teams/download-ticket"
	var ticket workloadArtifactTicketResponse
	if err := json.Unmarshal(call(http.MethodPost, ticketPath, member, "", http.StatusCreated), &ticket); err != nil {
		t.Fatal(err)
	}
	claims, err := workloadartifactaccess.Verify(ticket.Ticket, hmacKey, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	resolveArtifact := func(want int) {
		t.Helper()
		const path = "/v1/internal/resource-planes/rp_teams/workload-artifacts/artifact_teams/access"
		payload, err := json.Marshal(workloadArtifactAccessGrant{Claims: claims})
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(payload)))
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		const requestID = "req_11111111111111111111111111111111"
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(activeLookupTimestampHeader, timestamp)
		request.Header.Set(activeLookupRequestIDHeader, requestID)
		request.Header.Set(activeLookupSignatureHeader, signArtifactAccessRequest(hmacKey, path, timestamp, requestID, payload))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("resolve artifact: HTTP %d, want %d: %s", response.Code, want, response.Body)
		}
	}
	resolveArtifact(http.StatusOK)
	call(http.MethodDelete, memberPath, owner, "", http.StatusNoContent)
	resolveArtifact(http.StatusNotFound)
	call(http.MethodPost, ticketPath, member, "", http.StatusNotFound)
	call(http.MethodGet, runPath, member, "", http.StatusNotFound)
	call(http.MethodGet, base+"/workspaces/ws_teams", member, "", http.StatusNotFound)
	var workspacePage struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal(call(http.MethodGet, base+"/workspaces?limit=1", member, "", http.StatusOK), &workspacePage); err != nil || workspacePage.Total != 0 {
		t.Fatalf("revoked member's Workspace page: %+v, %v", workspacePage, err)
	}
	call(http.MethodPost, runPath+"/cancel", member, "", http.StatusNotFound)
	var page workloadRunListResponse
	if err := json.Unmarshal(call(http.MethodGet, runs+"?limit=1", member, "", http.StatusOK), &page); err != nil || len(page.Items) != 0 || page.Total != 0 {
		t.Fatalf("revoked member's workload page: %+v, %v", page, err)
	}
	call(http.MethodGet, runPath, owner, "", http.StatusOK)
	call(http.MethodDelete, grantPath, owner, "", http.StatusNoContent)
	call(http.MethodPut, teamPath, owner, `{"name":"Payment Platform"}`, http.StatusNoContent)
	call(http.MethodDelete, teamPath, member, "", http.StatusNotFound)
	call(http.MethodDelete, teamPath, owner, "", http.StatusNoContent)
	call(http.MethodGet, teamPath+"/members", owner, "", http.StatusNotFound)
	var auditCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE target_type='repository_team' AND target_id=$1`, team.ID).Scan(&auditCount); err != nil || auditCount != 8 {
		t.Fatalf("team audit count = %d, %v", auditCount, err)
	}
}
