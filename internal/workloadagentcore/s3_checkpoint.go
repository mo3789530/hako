package workloadagentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type checkpointS3API interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

type S3CheckpointStore struct {
	client checkpointS3API
	bucket string
	prefix string
	kmsKey string
}

var checkpointBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func NewS3CheckpointStore(client checkpointS3API, bucket, prefix, kmsKey string) (*S3CheckpointStore, error) {
	bucket = strings.TrimSpace(bucket)
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if client == nil || !checkpointBucket.MatchString(bucket) || strings.Contains(bucket, "..") || strings.ContainsAny(kmsKey, "\r\n\x00") {
		return nil, ErrSubprocessUnavailable
	}
	for _, part := range strings.Split(prefix, "/") {
		if prefix != "" && !checkpointPathPart.MatchString(part) {
			return nil, ErrSubprocessUnavailable
		}
	}
	return &S3CheckpointStore{client: client, bucket: bucket, prefix: prefix, kmsKey: strings.TrimSpace(kmsKey)}, nil
}

func (s *S3CheckpointStore) Save(ctx context.Context, request SaveCheckpointRequest) (CheckpointRef, error) {
	if s == nil || ctx == nil || ctx.Err() != nil || int64(len(request.Archive)) != request.Manifest.ArchiveBytes {
		return CheckpointRef{}, ErrSubprocessUnavailable
	}
	manifestBytes, err := request.Manifest.JSON()
	if err != nil {
		return CheckpointRef{}, ErrSubprocessUnavailable
	}
	manifestHash := sha256.Sum256(manifestBytes)
	archiveHash := sha256.Sum256(request.Archive)
	manifestDigest := hex.EncodeToString(manifestHash[:])
	archiveDigest := hex.EncodeToString(archiveHash[:])
	if subtle.ConstantTimeCompare([]byte(archiveDigest), []byte(request.Manifest.ArchiveSHA256)) != 1 {
		return CheckpointRef{}, ErrSubprocessUnavailable
	}
	ref := CheckpointRef{TenantID: request.Manifest.TenantID, RunID: request.Manifest.RunID, AttemptID: request.Manifest.AttemptID,
		Generation: request.Manifest.Generation, ManifestSHA256: manifestDigest}
	manifestKey, archiveKey, err := s.keys(ref)
	if err != nil {
		return CheckpointRef{}, err
	}
	if err := s.put(ctx, manifestKey, manifestBytes, manifestDigest, "application/json"); err != nil {
		return CheckpointRef{}, err
	}
	if err := s.put(ctx, archiveKey, request.Archive, archiveDigest, "application/zstd"); err != nil {
		return CheckpointRef{}, err
	}
	return ref, nil
}

func (s *S3CheckpointStore) Restore(ctx context.Context, ref CheckpointRef, destination string) error {
	if s == nil || ctx == nil || ctx.Err() != nil || destination == "" {
		return ErrSubprocessUnavailable
	}
	manifestKey, archiveKey, err := s.keys(ref)
	if err != nil {
		return err
	}
	manifestBytes, err := s.get(ctx, manifestKey)
	if err != nil {
		return err
	}
	var manifest CheckpointManifest
	if json.Unmarshal(manifestBytes, &manifest) != nil {
		return ErrSubprocessUnavailable
	}
	manifestDigest, err := manifest.SHA256()
	if err != nil || manifestDigest != ref.ManifestSHA256 || manifest.TenantID != ref.TenantID || manifest.RunID != ref.RunID ||
		manifest.AttemptID != ref.AttemptID || manifest.Generation != ref.Generation {
		return ErrSubprocessUnavailable
	}
	archive, err := s.get(ctx, archiveKey)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(archive)
	if int64(len(archive)) != manifest.ArchiveBytes || hex.EncodeToString(digest[:]) != manifest.ArchiveSHA256 {
		return ErrSubprocessUnavailable
	}
	return writeExclusive(destination, archive)
}

func (s *S3CheckpointStore) ReadManifest(ctx context.Context, ref CheckpointRef) (CheckpointManifest, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	manifestKey, _, err := s.keys(ref)
	if err != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	content, err := s.get(ctx, manifestKey)
	if err != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	var manifest CheckpointManifest
	if json.Unmarshal(content, &manifest) != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	digest, err := manifest.SHA256()
	if err != nil || digest != ref.ManifestSHA256 || manifest.TenantID != ref.TenantID || manifest.RunID != ref.RunID ||
		manifest.AttemptID != ref.AttemptID || manifest.Generation != ref.Generation {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	return manifest, nil
}

func (s *S3CheckpointStore) Delete(ctx context.Context, ref CheckpointRef) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrSubprocessUnavailable
	}
	manifestKey, archiveKey, err := s.keys(ref)
	if err != nil {
		return err
	}
	for _, key := range []string{manifestKey, archiveKey} {
		if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}); err != nil {
			return ErrSubprocessUnavailable
		}
	}
	return nil
}

func (s *S3CheckpointStore) keys(ref CheckpointRef) (string, string, error) {
	parts := []string{ref.TenantID, ref.RunID, ref.AttemptID, ref.Generation}
	for _, part := range parts {
		if !checkpointPathPart.MatchString(part) {
			return "", "", ErrSubprocessUnavailable
		}
	}
	if !checkpointDigest.MatchString(ref.ManifestSHA256) {
		return "", "", ErrSubprocessUnavailable
	}
	key := fmt.Sprintf("%s/%s/runs/%s/checkpoints/%s/%s/%s", s.prefix, parts[0], parts[1], parts[2], parts[3], ref.ManifestSHA256)
	key = strings.TrimPrefix(key, "/")
	return key + "/manifest.json", key + "/checkpoint.tar.zst", nil
}

func (s *S3CheckpointStore) put(ctx context.Context, key string, body []byte, digest, contentType string) error {
	sum, _ := hex.DecodeString(digest)
	input := &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key), Body: bytes.NewReader(body),
		ContentLength: aws.Int64(int64(len(body))), ContentType: aws.String(contentType),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(sum)), ServerSideEncryption: types.ServerSideEncryptionAes256}
	if s.kmsKey != "" {
		input.ServerSideEncryption = types.ServerSideEncryptionAwsKms
		input.SSEKMSKeyId = aws.String(s.kmsKey)
	}
	if _, err := s.client.PutObject(ctx, input); err != nil {
		return ErrSubprocessUnavailable
	}
	return nil
}

func (s *S3CheckpointStore) get(ctx context.Context, key string) ([]byte, error) {
	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil || output == nil || output.Body == nil {
		return nil, ErrSubprocessUnavailable
	}
	defer output.Body.Close()
	limit := int64(maxCheckpointArchiveBytes)
	if strings.HasSuffix(key, "/manifest.json") {
		limit = maxCheckpointManifestBytes
	}
	content, err := io.ReadAll(io.LimitReader(output.Body, limit+1))
	if err != nil {
		return nil, errors.Join(ErrSubprocessUnavailable, err)
	}
	if int64(len(content)) > limit {
		return nil, ErrSubprocessUnavailable
	}
	return content, nil
}
