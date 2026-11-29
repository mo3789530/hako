//go:build integration

package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mo3789530/hako/internal/auth"
	"github.com/mo3789530/hako/internal/store/dsql"
	"github.com/mo3789530/hako/internal/testutil"
)

func TestCodingAgentCapabilitiesReportsOnlyEnabledCombination(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := testutil.NewIsolatedPostgres(t)
	if err := dsql.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`INSERT INTO tenants(id,name,created_at) VALUES ('tenant_caps_api','Capabilities',now())`,
		`INSERT INTO users(id,cognito_subject,email,created_at) VALUES ('usr_caps_owner','caps-owner','',now()),('usr_caps_member','caps-member','',now())`,
		`INSERT INTO tenant_members(tenant_id,user_id,role,joined_at) VALUES ('tenant_caps_api','usr_caps_owner','owner',now()),('tenant_caps_api','usr_caps_member','member',now())`,
		`INSERT INTO tenant_github_installations(tenant_id,installation_id,account_login,status,requested_by,requested_at,updated_at) VALUES ('tenant_caps_api',7201,'acme','active','usr_caps_owner',now(),now())`,
		`INSERT INTO github_app_installation_bindings(installation_id,tenant_id,bound_at) VALUES (7201,'tenant_caps_api',now())`,
		`INSERT INTO github_app_registrations(id,github_app_id,mode,owner_tenant_id,slug,client_id,created_at) VALUES ('app_caps',7203,'tenant_owned','tenant_caps_api','caps-app','caps-client',now())`,
		`INSERT INTO github_credential_bindings(id,tenant_id,github_app_id,status,private_key_secret_ref,oauth_secret_ref,webhook_secret_ref,approved_at) VALUES ('ghcred_caps','tenant_caps_api',7203,'approved','secret://private','secret://oauth','secret://webhook',now())`,
		`INSERT INTO tenant_github_integrations(id,tenant_id,app_registration_id,github_app_id,credential_binding_id,status,config_revision,credential_generation,idempotency_key,request_sha256,created_by,created_at,updated_at) VALUES ('integration_caps','tenant_caps_api','app_caps',7203,'ghcred_caps','active',1,1,'integration-caps-key','aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa','usr_caps_owner',now(),now())`,
		`INSERT INTO tenant_github_app_installation_bindings(tenant_id,integration_id,installation_id,bound_at) VALUES ('tenant_caps_api','integration_caps',7201,now())`,
		`INSERT INTO tenant_github_repositories(tenant_id,installation_id,github_repository_id,owner_login,repository_name,default_branch,factory_enabled,factory_enabled_at,synchronized_at,agent_model_access_enabled,agent_model_access_enabled_at) VALUES ('tenant_caps_api',7201,7202,'acme','api','main',true,now(),now(),true,now())`,
		`INSERT INTO tenant_model_credential_bindings(id,tenant_id,provider,purpose,secret_arn,reader_role_arn,status,created_at,updated_at) VALUES ('binding_caps','tenant_caps_api','anthropic','native_agent','arn:aws:secretsmanager:ap-northeast-1:123456789012:secret:hako/caps','arn:aws:iam::123456789012:role/hako/tenant-model-credential-reader/tenant_caps_api','approved',now(),now())`,
	} {
		if _, err := pool.Exec(ctx, query); err != nil {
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
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString([]byte{1, 0, 1}),
		}}})
	}))
	defer keys.Close()
	issuer := keys.URL + "/pool"
	verifier, err := auth.NewCognitoVerifier(auth.CognitoVerifierConfig{Issuer: issuer, ClientID: "hako-cli"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(verifier, pool, WorkspaceCreateConfig{WorkloadRunsEnabled: true, CodingAgentRunsEnabled: true})
	path := "/v1/tenants/tenant_caps_api/coding-agent/capabilities?installation_id=7201&repository_id=7202"
	call := func(subject string) *httptest.ResponseRecorder {
		token := signTenantAPIToken(t, key, issuer, subject, "openid hako/api")
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	var response codingAgentCapabilitiesResponse
	if got := call("caps-member"); got.Code != http.StatusNotFound {
		t.Fatalf("non-admin must not inspect agent capabilities: HTTP %d %s", got.Code, got.Body.String())
	}
	got := call("caps-owner")
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &response) != nil || response.Enabled || response.Reason != "agent_model_access_unavailable" || len(response.SupportedCombinations) != 0 {
		t.Fatalf("capabilities without active model credential = HTTP %d %s", got.Code, got.Body.String())
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_github_repositories SET agent_model_access_enabled=false,agent_model_access_enabled_at=NULL WHERE tenant_id='tenant_caps_api'`); err != nil {
		t.Fatal(err)
	}
	got = call("caps-owner")
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &response) != nil || response.Enabled || response.Reason != "agent_model_access_unavailable" {
		t.Fatalf("capabilities with repository model access disabled = HTTP %d %s", got.Code, got.Body.String())
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_github_repositories SET agent_model_access_enabled=true,agent_model_access_enabled_at=now() WHERE tenant_id='tenant_caps_api'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO tenant_model_credentials(id,tenant_id,provider,purpose,binding_id,secret_version_id,status,credential_generation,created_by,updated_by,created_at,updated_at) VALUES ('credential_caps','tenant_caps_api','anthropic','native_agent','binding_caps','0123456789abcdef0123456789abcdef','active',1,'usr_caps_owner','usr_caps_owner',now(),now())`); err != nil {
		t.Fatal(err)
	}
	response = codingAgentCapabilitiesResponse{}
	got = call("caps-owner")
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &response) != nil || !response.Enabled || response.Reason != "" || len(response.SupportedCombinations) != 1 || response.Defaults == nil || *response.Defaults != response.SupportedCombinations[0] || response.Defaults.Runtime != "agentcore" || response.Defaults.Agent != "hako-coding-agent" || response.Defaults.Subprocess != "direct" {
		t.Fatalf("enabled capabilities must expose only the runnable combination: HTTP %d %s", got.Code, got.Body.String())
	}
	if strings.Contains(got.Body.String(), "speckit") || strings.Contains(got.Body.String(), "codex") || strings.Contains(got.Body.String(), "microvm") {
		t.Fatalf("capabilities advertised unavailable combinations: %s", got.Body.String())
	}
	create := func(task string) *httptest.ResponseRecorder {
		token := signTenantAPIToken(t, key, issuer, "caps-owner", "openid hako/api")
		body := `{"github_installation_id":7201,"github_repository_id":7202,"commit_sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","task":"` + task + `","runtime":"agentcore","agent":"hako-coding-agent","subprocess":"direct"}`
		request := httptest.NewRequest(http.MethodPost, "/v1/tenants/tenant_caps_api/coding-agent/runs", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", "web-create-caps-0001")
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	created := create("Implement the request")
	if created.Code != http.StatusAccepted {
		t.Fatalf("create Coding Agent Run = HTTP %d %s", created.Code, created.Body.String())
	}
	var run struct {
		ID           string `json:"id"`
		Kind         string `json:"kind"`
		TriggerEvent string `json:"trigger_event"`
		CommitSHA    string `json:"commit_sha"`
		Subprocess   string `json:"subprocess_type"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &run); err != nil || run.ID == "" || run.Kind != "agent" || run.TriggerEvent != "web" || run.CommitSHA != strings.Repeat("a", 40) || run.Subprocess != "direct" {
		t.Fatalf("created Web Agent Run = %+v error=%v body=%s", run, err, created.Body.String())
	}
	if duplicate := create("Implement the request"); duplicate.Code != http.StatusAccepted || !strings.Contains(duplicate.Body.String(), `"id":"`+run.ID+`"`) {
		t.Fatalf("idempotent retry did not return the existing Run: HTTP %d %s", duplicate.Code, duplicate.Body.String())
	}
	if conflict := create("Different request"); conflict.Code != http.StatusConflict {
		t.Fatalf("reused idempotency key with different task must conflict: HTTP %d %s", conflict.Code, conflict.Body.String())
	}
	var sourceType string
	var issueNumber, commentID int64
	if err := pool.QueryRow(ctx, `SELECT source_type,issue_number,comment_id FROM workload_agent_tasks WHERE tenant_id='tenant_caps_api' AND workload_run_id=$1`, run.ID).Scan(&sourceType, &issueNumber, &commentID); err != nil || sourceType != "web" || issueNumber != 0 || commentID != 0 {
		t.Fatalf("Web Agent task source identity = %q issue=%d comment=%d error=%v", sourceType, issueNumber, commentID, err)
	}
}
