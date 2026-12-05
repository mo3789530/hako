package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
)

var ErrHTTPSubprocessResumeBroker = errors.New("Control Plane did not return approved Subprocess resume material")

const (
	maxSubprocessResumeBrokerRequestBytes  = 4096
	maxSubprocessResumeBrokerResponseBytes = 12 << 20
)

type SubprocessResumeLookupRequest struct {
	SchemaVersion    int                              `json:"schema_version"`
	ResourcePlaneID  domain.ResourcePlaneID           `json:"resource_plane_id"`
	TenantID         string                           `json:"tenant_id"`
	RunID            string                           `json:"run_id"`
	AttemptID        string                           `json:"attempt_id"`
	Generation       int64                            `json:"generation"`
	IdempotencyToken string                           `json:"idempotency_token"`
	Subprocess       workloadagentcore.SubprocessSpec `json:"subprocess"`
	CommitSHA        string                           `json:"commit_sha"`
	SourceSHA256     string                           `json:"source_sha256"`
}

type SubprocessResumeLookupResponse struct {
	SchemaVersion int                      `json:"schema_version"`
	Material      SubprocessResumeMaterial `json:"material"`
}

type HTTPSubprocessResumeBrokerConfig struct {
	Endpoint        string
	ResourcePlaneID domain.ResourcePlaneID
	HMACKey         []byte
	Transport       http.RoundTripper
	Now             func() time.Time
	Random          io.Reader
}

type HTTPSubprocessResumeBroker struct {
	endpoint string
	planeID  domain.ResourcePlaneID
	key      []byte
	client   *http.Client
	now      func() time.Time
	random   io.Reader
}

func NewHTTPSubprocessResumeBroker(config HTTPSubprocessResumeBrokerConfig) (*HTTPSubprocessResumeBroker, error) {
	endpoint, err := url.Parse(strings.TrimSpace(config.Endpoint))
	if err != nil || endpoint == nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.Path != "" || endpoint.RawPath != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		config.ResourcePlaneID == "" || len(config.HMACKey) < 32 {
		return nil, ErrHTTPSubprocessResumeBroker
	}
	transport := config.Transport
	if transport == nil {
		transport = &http.Transport{Proxy: nil, TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 5 * time.Second,
			IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 2}
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	random := config.Random
	if random == nil {
		random = rand.Reader
	}
	return &HTTPSubprocessResumeBroker{endpoint: strings.TrimRight(endpoint.String(), "/"), planeID: config.ResourcePlaneID,
		key: append([]byte(nil), config.HMACKey...), client: &http.Client{Transport: transport, Timeout: metadataRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, now: now, random: random}, nil
}

func (b *HTTPSubprocessResumeBroker) ResolveApprovedSubprocessResume(ctx context.Context,
	base workloadagentcore.SubprocessInvocationRequest) (SubprocessResumeMaterial, error) {
	if b == nil || b.client == nil || ctx == nil || ctx.Err() != nil || base.Mode != workloadagentcore.SubprocessInvocationStart ||
		base.Command.ResourcePlaneID != string(b.planeID) || base.Command.Generation < 2 || base.Subprocess.Type != "speckit" ||
		base.Subprocess.Version != "1" || base.CommitSHA == "" || base.SourceSHA256 == "" {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	lookup := SubprocessResumeLookupRequest{SchemaVersion: 1, ResourcePlaneID: b.planeID,
		TenantID: base.Command.TenantID, RunID: base.Command.WorkloadRunID, AttemptID: base.Command.AttemptID,
		Generation: base.Command.Generation, IdempotencyToken: base.Command.IdempotencyToken,
		Subprocess: base.Subprocess, CommitSHA: base.CommitSHA, SourceSHA256: base.SourceSHA256}
	body, err := json.Marshal(lookup)
	if err != nil || len(body) == 0 || len(body) > maxSubprocessResumeBrokerRequestBytes {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	var nonce [16]byte
	if _, err := io.ReadFull(b.random, nonce[:]); err != nil {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	reportID := hex.EncodeToString(nonce[:])
	timestamp := strconv.FormatInt(b.now().UTC().Unix(), 10)
	path := "/v1/internal/resource-planes/" + url.PathEscape(string(b.planeID)) + "/workload-subprocess-resumes"
	u, err := url.Parse(b.endpoint + path)
	if err != nil {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Hako-Report-ID", reportID)
	request.Header.Set("X-Hako-Timestamp", timestamp)
	request.Header.Set("X-Hako-Signature", subprocessHandoffSignature(b.key, http.MethodPost, u.EscapedPath(), timestamp, reportID, body))
	response, err := b.client.Do(request)
	if err != nil {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxSubprocessResumeBrokerResponseBytes+1))
	if err != nil || len(responseBody) == 0 || len(responseBody) > maxSubprocessResumeBrokerResponseBytes {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.DisallowUnknownFields()
	var result SubprocessResumeLookupResponse
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || result.SchemaVersion != 1 ||
		result.Material.Decision == "" || result.Material.Snapshot.TenantID != base.Command.TenantID ||
		result.Material.Snapshot.RunID != base.Command.WorkloadRunID || result.Material.Snapshot.Subprocess.Type != "speckit" {
		return SubprocessResumeMaterial{}, ErrHTTPSubprocessResumeBroker
	}
	return result.Material, nil
}

var _ SubprocessResumeBroker = (*HTTPSubprocessResumeBroker)(nil)
