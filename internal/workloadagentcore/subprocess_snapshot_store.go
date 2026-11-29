package workloadagentcore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

var ErrSubprocessSnapshotConflict = errors.New("Subprocess snapshot already exists with different content")

type FilesystemSubprocessSnapshotStore struct{ Root string }

func (s FilesystemSubprocessSnapshotStore) Save(ctx context.Context, snapshot SubprocessSnapshot) (SubprocessSnapshotRef, error) {
	if ctx == nil || ctx.Err() != nil || s.Root == "" {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	encoded, ref, err := encodeSubprocessSnapshot(snapshot)
	if err != nil {
		return SubprocessSnapshotRef{}, err
	}
	objectPath, err := s.objectPath(ref)
	if err != nil {
		return SubprocessSnapshotRef{}, err
	}
	if err := os.MkdirAll(filepath.Dir(objectPath), 0700); err != nil {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	if err := writeExclusive(objectPath, encoded); err == nil {
		return ref, nil
	} else if !errors.Is(err, os.ErrExist) {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	// Idempotent retries may observe the same immutable object. Never replace
	// it; read and validate its bytes before treating the retry as successful.
	existing, loadErr := s.Load(ctx, ref)
	if loadErr == nil {
		existingBytes, _ := EncodeSubprocessSnapshot(existing)
		if string(existingBytes) == string(encoded) {
			return ref, nil
		}
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshotConflict
	}
	return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
}

func (s FilesystemSubprocessSnapshotStore) Load(ctx context.Context, ref SubprocessSnapshotRef) (SubprocessSnapshot, error) {
	if ctx == nil || ctx.Err() != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	objectPath, err := s.objectPath(ref)
	if err != nil {
		return SubprocessSnapshot{}, err
	}
	info, err := os.Stat(objectPath)
	if err != nil || info.Size() < 1 || info.Size() > maxSubprocessSnapshotBytes {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	encoded, err := os.ReadFile(objectPath)
	if err != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	return decodeSubprocessSnapshotRef(encoded, ref)
}

func (s FilesystemSubprocessSnapshotStore) Delete(ctx context.Context, ref SubprocessSnapshotRef) error {
	if ctx == nil || ctx.Err() != nil {
		return ErrSubprocessSnapshot
	}
	objectPath, err := s.objectPath(ref)
	if err != nil {
		return err
	}
	if err := os.Remove(objectPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return ErrSubprocessSnapshot
	}
	return nil
}

func (s FilesystemSubprocessSnapshotStore) objectPath(ref SubprocessSnapshotRef) (string, error) {
	if s.Root == "" || ref.Validate() != nil {
		return "", ErrSubprocessSnapshot
	}
	return filepath.Join(s.Root, ref.TenantID, "runs", ref.RunID, "subprocess", ref.SubprocessType, "state", ref.AttemptID,
		fmt.Sprintf("generation-%03d", ref.Generation), fmt.Sprintf("revision-%06d", ref.Revision), ref.SHA256+".json"), nil
}

// MemorySubprocessSnapshotStore is a deterministic test adapter. Values are
// copied at the boundary so callers cannot mutate a saved snapshot in place.
type MemorySubprocessSnapshotStore struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func NewMemorySubprocessSnapshotStore() *MemorySubprocessSnapshotStore {
	return &MemorySubprocessSnapshotStore{objects: make(map[string][]byte)}
}

func (s *MemorySubprocessSnapshotStore) Save(ctx context.Context, snapshot SubprocessSnapshot) (SubprocessSnapshotRef, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	encoded, ref, err := encodeSubprocessSnapshot(snapshot)
	if err != nil {
		return SubprocessSnapshotRef{}, err
	}
	key, _ := subprocessSnapshotKey(ref)
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.objects[key]; ok && string(previous) != string(encoded) {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshotConflict
	}
	s.objects[key] = append([]byte(nil), encoded...)
	return ref, nil
}

func (s *MemorySubprocessSnapshotStore) Load(ctx context.Context, ref SubprocessSnapshotRef) (SubprocessSnapshot, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	key, err := subprocessSnapshotKey(ref)
	if err != nil {
		return SubprocessSnapshot{}, err
	}
	s.mu.Lock()
	encoded := append([]byte(nil), s.objects[key]...)
	s.mu.Unlock()
	if len(encoded) == 0 {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	return decodeSubprocessSnapshotRef(encoded, ref)
}

func (s *MemorySubprocessSnapshotStore) Delete(ctx context.Context, ref SubprocessSnapshotRef) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrSubprocessSnapshot
	}
	key, err := subprocessSnapshotKey(ref)
	if err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.objects, key)
	s.mu.Unlock()
	return nil
}

type S3SubprocessSnapshotStore struct {
	client checkpointS3API
	bucket string
	prefix string
	kmsKey string
}

func NewS3SubprocessSnapshotStore(client checkpointS3API, bucket, prefix, kmsKey string) (*S3SubprocessSnapshotStore, error) {
	bucket = strings.TrimSpace(bucket)
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if client == nil || !checkpointBucket.MatchString(bucket) || strings.Contains(bucket, "..") || strings.ContainsAny(kmsKey, "\r\n\x00") {
		return nil, ErrSubprocessSnapshot
	}
	for _, part := range strings.Split(prefix, "/") {
		if prefix != "" && !checkpointPathPart.MatchString(part) {
			return nil, ErrSubprocessSnapshot
		}
	}
	return &S3SubprocessSnapshotStore{client: client, bucket: bucket, prefix: prefix, kmsKey: strings.TrimSpace(kmsKey)}, nil
}

func (s *S3SubprocessSnapshotStore) Save(ctx context.Context, snapshot SubprocessSnapshot) (SubprocessSnapshotRef, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
	}
	encoded, ref, err := encodeSubprocessSnapshot(snapshot)
	if err != nil {
		return SubprocessSnapshotRef{}, err
	}
	key, err := s.objectKey(ref)
	if err != nil {
		return SubprocessSnapshotRef{}, err
	}
	digestBytes, _ := hex.DecodeString(ref.SHA256)
	input := &s3.PutObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key), Body: bytes.NewReader(encoded),
		ContentLength: aws.Int64(int64(len(encoded))), ContentType: aws.String("application/json"),
		ChecksumSHA256: aws.String(base64.StdEncoding.EncodeToString(digestBytes)), IfNoneMatch: aws.String("*"),
		ServerSideEncryption: types.ServerSideEncryptionAes256}
	if s.kmsKey != "" {
		input.ServerSideEncryption = types.ServerSideEncryptionAwsKms
		input.SSEKMSKeyId = aws.String(s.kmsKey)
	}
	if _, err := s.client.PutObject(ctx, input); err == nil {
		return ref, nil
	}
	// A failed conditional write is accepted only if the object already stored
	// under this content-addressed key is byte-for-byte the same snapshot.
	existing, loadErr := s.Load(ctx, ref)
	if loadErr == nil {
		existingBytes, _ := EncodeSubprocessSnapshot(existing)
		if string(existingBytes) == string(encoded) {
			return ref, nil
		}
		return SubprocessSnapshotRef{}, ErrSubprocessSnapshotConflict
	}
	return SubprocessSnapshotRef{}, ErrSubprocessSnapshot
}

func (s *S3SubprocessSnapshotStore) Load(ctx context.Context, ref SubprocessSnapshotRef) (SubprocessSnapshot, error) {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	key, err := s.objectKey(ref)
	if err != nil {
		return SubprocessSnapshot{}, err
	}
	output, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil || output == nil || output.Body == nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	defer output.Body.Close()
	encoded, err := io.ReadAll(io.LimitReader(output.Body, maxSubprocessSnapshotBytes+1))
	if err != nil || len(encoded) > maxSubprocessSnapshotBytes {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	return decodeSubprocessSnapshotRef(encoded, ref)
}

func (s *S3SubprocessSnapshotStore) Delete(ctx context.Context, ref SubprocessSnapshotRef) error {
	if s == nil || ctx == nil || ctx.Err() != nil {
		return ErrSubprocessSnapshot
	}
	key, err := s.objectKey(ref)
	if err != nil {
		return err
	}
	if _, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)}); err != nil {
		return ErrSubprocessSnapshot
	}
	return nil
}

func (s *S3SubprocessSnapshotStore) objectKey(ref SubprocessSnapshotRef) (string, error) {
	key, err := subprocessSnapshotKey(ref)
	if err != nil {
		return "", err
	}
	key = strings.TrimPrefix(key, "/")
	if s.prefix != "" {
		key = s.prefix + "/" + key
	}
	return key, nil
}

func encodeSubprocessSnapshot(snapshot SubprocessSnapshot) ([]byte, SubprocessSnapshotRef, error) {
	encoded, err := EncodeSubprocessSnapshot(snapshot)
	if err != nil {
		return nil, SubprocessSnapshotRef{}, err
	}
	digest := sha256.Sum256(encoded)
	ref := SubprocessSnapshotRef{TenantID: snapshot.TenantID, RunID: snapshot.RunID, AttemptID: snapshot.AttemptID,
		SubprocessType: snapshot.Subprocess.Type, Generation: snapshot.Generation, Revision: snapshot.Revision, SHA256: hex.EncodeToString(digest[:])}
	return encoded, ref, nil
}

func decodeSubprocessSnapshotRef(encoded []byte, ref SubprocessSnapshotRef) (SubprocessSnapshot, error) {
	if ref.Validate() != nil {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	snapshot, err := DecodeSubprocessSnapshot(encoded)
	if err != nil || snapshot.TenantID != ref.TenantID || snapshot.RunID != ref.RunID || snapshot.AttemptID != ref.AttemptID ||
		snapshot.Subprocess.Type != ref.SubprocessType || snapshot.Generation != ref.Generation || snapshot.Revision != ref.Revision {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	digest := sha256.Sum256(encoded)
	if hex.EncodeToString(digest[:]) != ref.SHA256 {
		return SubprocessSnapshot{}, ErrSubprocessSnapshot
	}
	return snapshot, nil
}

func subprocessSnapshotKey(ref SubprocessSnapshotRef) (string, error) {
	if ref.Validate() != nil {
		return "", ErrSubprocessSnapshot
	}
	return fmt.Sprintf("%s/runs/%s/subprocess/%s/state/%s/generation-%03d/revision-%06d/%s.json",
		ref.TenantID, ref.RunID, ref.SubprocessType, ref.AttemptID, ref.Generation, ref.Revision, ref.SHA256), nil
}
