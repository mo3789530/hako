//go:build awsemulator

package awsemulator_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/mo3789530/hako/internal/domain"
	"github.com/mo3789530/hako/internal/workloadagentcore"
	"github.com/mo3789530/hako/internal/workloadcontroller"
	"github.com/mo3789530/hako/internal/workloadjobs"
)

func TestS3CheckpointStoreAgainstAWSEmulator(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config := emulatorConfig(t, ctx)
	client := s3.NewFromConfig(config, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(emulatorEndpoint(t))
	})
	bucket := uniqueName("hako-checkpoint-test")
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("create emulator bucket: %v", err)
	}
	defer func() {
		_, _ = client.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	}()

	store, err := workloadagentcore.NewS3CheckpointStore(client, bucket, "emulator-tests", "")
	if err != nil {
		t.Fatal(err)
	}
	archive := []byte("checkpoint bytes from AWS Emulator integration test")
	archiveDigest := sha256.Sum256(archive)
	manifest := workloadagentcore.CheckpointManifest{
		SchemaVersion: 2,
		TenantID:      "tenant_emulator",
		RunID:         uniqueName("run"),
		AttemptID:     "attempt_1",
		Generation:    "generation_1",
		Subprocess:    workloadagentcore.SubprocessSpec{Type: "direct", Version: "1"},
		CommitSHA:     strings.Repeat("a", 40),
		SourceSHA256:  strings.Repeat("b", 64),
		ArchiveSHA256: hex.EncodeToString(archiveDigest[:]),
		ArchiveBytes:  int64(len(archive)),
	}
	ref, err := store.Save(ctx, workloadagentcore.SaveCheckpointRequest{Manifest: manifest, Archive: archive})
	if err != nil {
		t.Fatalf("save checkpoint through AWS SDK S3 client: %v", err)
	}
	loadedManifest, err := store.ReadManifest(ctx, ref)
	if err != nil || loadedManifest.ArchiveSHA256 != manifest.ArchiveSHA256 || loadedManifest.SourceSHA256 != manifest.SourceSHA256 {
		t.Fatalf("read checkpoint manifest through AWS SDK S3 client: %+v, %v", loadedManifest, err)
	}
	destination := filepath.Join(t.TempDir(), "checkpoint.tar.zst")
	if err := store.Restore(ctx, ref, destination); err != nil {
		t.Fatalf("restore checkpoint through AWS SDK S3 client: %v", err)
	}
	restored, err := os.ReadFile(destination)
	if err != nil || string(restored) != string(archive) {
		t.Fatalf("restored checkpoint = %q, err=%v", restored, err)
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatalf("delete checkpoint through AWS SDK S3 client: %v", err)
	}
}

func TestS3SubprocessSnapshotStoreAgainstAWSEmulator(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config := emulatorConfig(t, ctx)
	client := s3.NewFromConfig(config, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(emulatorEndpoint(t))
	})
	bucket := uniqueName("hako-subprocess-state-test")
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("create emulator bucket: %v", err)
	}
	defer func() {
		_, _ = client.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: aws.String(bucket)})
	}()

	store, err := workloadagentcore.NewS3SubprocessSnapshotStore(client, bucket, "emulator-tests", "")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := workloadagentcore.SubprocessSnapshot{
		SchemaVersion: 1,
		TenantID:      "tenant_emulator",
		RunID:         uniqueName("run"),
		AttemptID:     "attempt_1",
		Generation:    1,
		Revision:      1,
		Subprocess:    workloadagentcore.SubprocessStateSpec{Type: "speckit", Version: "1"},
		WorkflowRunID: "workflow_1",
		State:         workloadagentcore.ProcessWaiting,
		CurrentStep:   "review-spec",
		Approval:      &workloadagentcore.SubprocessApproval{ID: "approval_1", Revision: 1, Summary: "Review generated specification"},
		UpdatedAt:     time.Now().UTC(),
	}
	ref, err := store.Save(ctx, snapshot)
	if err != nil {
		t.Fatalf("save subprocess snapshot through AWS SDK S3 client: %v", err)
	}
	if retry, err := store.Save(ctx, snapshot); err != nil || retry != ref {
		t.Fatalf("idempotent snapshot save = %+v, %v; want %+v", retry, err, ref)
	}
	loaded, err := store.Load(ctx, ref)
	if err != nil || loaded.RunID != snapshot.RunID || loaded.State != workloadagentcore.ProcessWaiting ||
		loaded.Approval == nil || loaded.Approval.ID != snapshot.Approval.ID || loaded.CurrentStep != snapshot.CurrentStep {
		t.Fatalf("loaded subprocess snapshot = %+v, %v", loaded, err)
	}
	wrongRevision := ref
	wrongRevision.Revision++
	if _, err := store.Load(ctx, wrongRevision); err == nil {
		t.Fatal("loaded snapshot using a mismatched revision reference")
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatalf("delete subprocess snapshot through AWS SDK S3 client: %v", err)
	}
	if _, err := store.Load(ctx, ref); err == nil {
		t.Fatal("loaded deleted subprocess snapshot")
	}
}

func TestWorkloadResultPublisherAgainstAWSEmulator(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config := emulatorConfig(t, ctx)
	client := sqs.NewFromConfig(config, func(options *sqs.Options) {
		options.BaseEndpoint = aws.String(emulatorEndpoint(t))
	})
	queueName := uniqueName("hako-result-test")
	created, err := client.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(queueName)})
	if err != nil || created.QueueUrl == nil {
		t.Fatalf("create emulator queue: output=%+v err=%v", created, err)
	}
	defer func() {
		_, _ = client.DeleteQueue(context.Background(), &sqs.DeleteQueueInput{QueueUrl: created.QueueUrl})
	}()

	publisher, err := workloadcontroller.NewSQSResultPublisher(client, aws.ToString(created.QueueUrl))
	if err != nil {
		t.Fatalf("construct workload result publisher from emulator queue URL: %v", err)
	}
	result := workloadjobs.WorkloadResult{
		SchemaVersion:   1,
		TenantID:        "tenant_emulator",
		WorkloadRunID:   domain.WorkloadRunID(uniqueName("run")),
		AttemptID:       "attempt_1",
		Generation:      1,
		ResourcePlaneID: "rp_emulator",
		CommitSHA:       strings.Repeat("b", 40),
		Status:          domain.WorkloadSucceeded,
		CompletedAt:     time.Now().UTC(),
	}
	if err := publisher.Publish(ctx, result); err != nil {
		t.Fatalf("publish workload result through AWS SDK SQS client: %v", err)
	}
	received, err := client.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            created.QueueUrl,
		MaxNumberOfMessages: 1,
		WaitTimeSeconds:     1,
	})
	if err != nil || len(received.Messages) != 1 || received.Messages[0].Body == nil {
		t.Fatalf("receive workload result: output=%+v err=%v", received, err)
	}
	var got workloadjobs.WorkloadResult
	if err := json.Unmarshal([]byte(aws.ToString(received.Messages[0].Body)), &got); err != nil {
		t.Fatalf("decode workload result message: %v", err)
	}
	if got.TenantID != result.TenantID || got.WorkloadRunID != result.WorkloadRunID || got.Status != result.Status ||
		got.AttemptID != result.AttemptID || got.CommitSHA != result.CommitSHA {
		t.Fatalf("received workload result = %+v, want %+v", got, result)
	}
}

func TestSecretsManagerAndSTSAgainstAWSEmulator(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	config := emulatorConfig(t, ctx)
	client := secretsmanager.NewFromConfig(config, func(options *secretsmanager.Options) {
		options.BaseEndpoint = aws.String(emulatorEndpoint(t))
	})
	secretName := uniqueName("hako-test-secret")
	secretValue := "emulator-only-test-value"
	created, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(secretName),
		SecretString: aws.String(secretValue),
	})
	if err != nil || created.ARN == nil {
		t.Fatalf("create emulator secret: output=%+v err=%v", created, err)
	}
	defer func() {
		_, _ = client.DeleteSecret(context.Background(), &secretsmanager.DeleteSecretInput{
			SecretId:                   created.ARN,
			ForceDeleteWithoutRecovery: aws.Bool(true),
		})
	}()
	read, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: created.ARN})
	if err != nil || aws.ToString(read.SecretString) != secretValue {
		t.Fatalf("read emulator secret = %q, err=%v", aws.ToString(read.SecretString), err)
	}
}

func emulatorConfig(t *testing.T, ctx context.Context) aws.Config {
	t.Helper()
	endpoint := emulatorEndpoint(t)
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed == nil || parsed.Scheme != "https" || parsed.Hostname() != "127.0.0.1" || parsed.Port() == "" ||
		parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		t.Fatalf("HAKO_AWS_EMULATOR_ENDPOINT must be an explicit https://127.0.0.1:<port> endpoint")
	}
	credentialFile := os.Getenv("AWS_SHARED_CREDENTIALS_FILE")
	caBundle := os.Getenv("AWS_CA_BUNDLE")
	if credentialFile == "" || caBundle == "" || os.Getenv("AWS_ACCESS_KEY_ID") != "" || os.Getenv("AWS_SECRET_ACCESS_KEY") != "" ||
		os.Getenv("AWS_SESSION_TOKEN") != "" || os.Getenv("AWS_PROFILE") != "" {
		t.Fatal("AWS Emulator credential files and CA bundle are required; ambient AWS credentials must be unset")
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"))
	if err != nil {
		t.Fatalf("load isolated AWS Emulator config: %v", err)
	}
	loadedCredentials, err := cfg.Credentials.Retrieve(ctx)
	if err != nil || !strings.HasPrefix(loadedCredentials.AccessKeyID, "EMULATOR") {
		t.Fatalf("refusing non-emulator credentials from %s", credentialFile)
	}
	stsClient := sts.NewFromConfig(cfg, func(options *sts.Options) { options.BaseEndpoint = aws.String(endpoint) })
	identity, err := stsClient.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		t.Fatalf("verify AWS Emulator caller identity: %v", err)
	}
	if aws.ToString(identity.Account) != "000000000000" || !strings.Contains(aws.ToString(identity.Arn), "/emulator") {
		t.Fatalf("refusing non-emulator AWS identity: account=%q arn=%q", aws.ToString(identity.Account), aws.ToString(identity.Arn))
	}
	return cfg
}

func emulatorEndpoint(t *testing.T) string {
	t.Helper()
	return os.Getenv("HAKO_AWS_EMULATOR_ENDPOINT")
}

func uniqueName(prefix string) string {
	return fmt.Sprintf("%s-%x", prefix, time.Now().UTC().UnixNano())
}
