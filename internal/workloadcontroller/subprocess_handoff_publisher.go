package workloadcontroller

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadjournal"
)

var ErrSubprocessHandoffPublish = errors.New("Control Plane rejected the Subprocess handoff")

type SubprocessHandoffResultPublisher interface {
	Publish(context.Context, workloadjournal.Command, SubprocessHandoff) error
}

const (
	maxSubprocessHandoffResponseBytes = 4096
	maxSubprocessHandoffBodyBytes     = 2 << 20
)

type SubprocessHandoffPublisherConfig struct {
	Endpoint        string
	ResourcePlaneID domain.ResourcePlaneID
	HMACKey         []byte
	Transport       http.RoundTripper
	Now             func() time.Time
	Random          io.Reader
}

type ControlPlaneSubprocessHandoffPublisher struct {
	endpoint string
	planeID  domain.ResourcePlaneID
	key      []byte
	client   *http.Client
	now      func() time.Time
	random   io.Reader
}

func NewControlPlaneSubprocessHandoffPublisher(config SubprocessHandoffPublisherConfig) (*ControlPlaneSubprocessHandoffPublisher, error) {
	endpoint, err := url.Parse(strings.TrimSpace(config.Endpoint))
	if err != nil || endpoint == nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.Path != "" || endpoint.RawPath != "" || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		config.ResourcePlaneID == "" || len(config.HMACKey) < 32 {
		return nil, ErrSubprocessHandoffPublish
	}
	now := config.Now
	if now == nil {
		now = time.Now
	}
	random := config.Random
	if random == nil {
		random = rand.Reader
	}
	transport := config.Transport
	if transport == nil {
		transport = &http.Transport{Proxy: nil, TLSHandshakeTimeout: 2 * time.Second, ResponseHeaderTimeout: 3 * time.Second,
			IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 2}
	}
	return &ControlPlaneSubprocessHandoffPublisher{endpoint: strings.TrimRight(endpoint.String(), "/"), planeID: config.ResourcePlaneID,
		key: append([]byte(nil), config.HMACKey...), client: &http.Client{Transport: transport, Timeout: metadataRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, now: now, random: random}, nil
}

func (p *ControlPlaneSubprocessHandoffPublisher) Publish(ctx context.Context, command workloadjournal.Command, handoff SubprocessHandoff) error {
	if p == nil || p.client == nil || ctx == nil || ctx.Err() != nil || command.ResourcePlaneID != string(p.planeID) ||
		!metadataIDPattern.MatchString(command.TenantID) || !metadataIDPattern.MatchString(command.WorkloadRunID) ||
		!metadataIDPattern.MatchString(command.AttemptID) || command.Generation < 1 || handoff.Attempt.ResourcePlaneID != string(p.planeID) ||
		handoff.Attempt.TenantID != command.TenantID || handoff.Attempt.RunID != command.WorkloadRunID ||
		handoff.Attempt.AttemptID != command.AttemptID || handoff.Attempt.Generation != command.Generation {
		return ErrSubprocessHandoffPublish
	}
	body, err := json.Marshal(handoff)
	if err != nil || len(body) == 0 || len(body) > maxSubprocessHandoffBodyBytes {
		return ErrSubprocessHandoffPublish
	}
	var nonce [16]byte
	if _, err := io.ReadFull(p.random, nonce[:]); err != nil {
		return ErrSubprocessHandoffPublish
	}
	reportID := hex.EncodeToString(nonce[:])
	timestamp := strconv.FormatInt(p.now().UTC().Unix(), 10)
	path := "/v1/internal/resource-planes/" + url.PathEscape(string(p.planeID)) + "/workload-subprocess-handoffs"
	u, err := url.Parse(p.endpoint + path)
	if err != nil {
		return ErrSubprocessHandoffPublish
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return ErrSubprocessHandoffPublish
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hako-Report-ID", reportID)
	req.Header.Set("X-Hako-Timestamp", timestamp)
	req.Header.Set("X-Hako-Signature", subprocessHandoffSignature(p.key, http.MethodPost, u.EscapedPath(), timestamp, reportID, body))
	response, err := p.client.Do(req)
	if err != nil {
		return ErrSubprocessHandoffPublish
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return ErrSubprocessHandoffPublish
	}
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, maxSubprocessHandoffResponseBytes+1))
	if err != nil || len(responseBody) == 0 || len(responseBody) > maxSubprocessHandoffResponseBytes {
		return ErrSubprocessHandoffPublish
	}
	var result struct {
		Accepted bool                    `json:"accepted"`
		State    domain.WorkloadRunState `json:"state"`
		Revision int64                   `json:"revision"`
	}
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || !result.Accepted ||
		result.State != domain.WorkloadWaitingApproval || result.Revision < 1 {
		return ErrSubprocessHandoffPublish
	}
	return nil
}

func subprocessHandoffSignature(key []byte, method, path, timestamp, reportID string, body []byte) string {
	bodyHash := sha256.Sum256(body)
	message := fmt.Sprintf("%s\n%s\n%s\n%s\n%s", method, path, timestamp, reportID, hex.EncodeToString(bodyHash[:]))
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(message))
	return hex.EncodeToString(mac.Sum(nil))
}
