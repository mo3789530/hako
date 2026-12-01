package workloadagentcore

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
)

var checkpointPathPart = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type FilesystemCheckpointStore struct{ Root string }

func (s FilesystemCheckpointStore) Save(ctx context.Context, request SaveCheckpointRequest) (CheckpointRef, error) {
	if ctx == nil || ctx.Err() != nil || s.Root == "" || int64(len(request.Archive)) != request.Manifest.ArchiveBytes {
		return CheckpointRef{}, ErrSubprocessUnavailable
	}
	manifestDigest, err := request.Manifest.SHA256()
	archiveDigest := sha256.Sum256(request.Archive)
	if err != nil || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(archiveDigest[:])), []byte(request.Manifest.ArchiveSHA256)) != 1 {
		return CheckpointRef{}, ErrSubprocessUnavailable
	}
	ref := CheckpointRef{TenantID: request.Manifest.TenantID, RunID: request.Manifest.RunID, AttemptID: request.Manifest.AttemptID,
		Generation: request.Manifest.Generation, ManifestSHA256: manifestDigest}
	directory, err := s.directory(ref)
	if err != nil {
		return CheckpointRef{}, err
	}
	if err := os.MkdirAll(filepath.Dir(directory), 0700); err != nil {
		return CheckpointRef{}, err
	}
	temporary, err := os.MkdirTemp(filepath.Dir(directory), ".checkpoint-*")
	if err != nil {
		return CheckpointRef{}, err
	}
	defer os.RemoveAll(temporary)
	manifest, _ := request.Manifest.JSON()
	if err := writeExclusive(filepath.Join(temporary, "manifest.json"), manifest); err != nil {
		return CheckpointRef{}, err
	}
	if err := writeExclusive(filepath.Join(temporary, "checkpoint.tar.zst"), request.Archive); err != nil {
		return CheckpointRef{}, err
	}
	if err := os.MkdirAll(filepath.Dir(directory), 0700); err != nil {
		return CheckpointRef{}, err
	}
	if err := os.Rename(temporary, directory); err != nil {
		return CheckpointRef{}, err
	}
	return ref, nil
}

func (s FilesystemCheckpointStore) Restore(ctx context.Context, ref CheckpointRef, destination string) error {
	if ctx == nil || ctx.Err() != nil || destination == "" {
		return ErrSubprocessUnavailable
	}
	directory, err := s.directory(ref)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(directory, "manifest.json")
	manifestInfo, err := os.Stat(manifestPath)
	if err != nil || manifestInfo.Size() > maxCheckpointManifestBytes {
		return ErrSubprocessUnavailable
	}
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		return ErrSubprocessUnavailable
	}
	var manifest CheckpointManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return err
	}
	digest, err := manifest.SHA256()
	if err != nil || digest != ref.ManifestSHA256 || manifest.TenantID != ref.TenantID || manifest.RunID != ref.RunID ||
		manifest.AttemptID != ref.AttemptID || manifest.Generation != ref.Generation {
		return ErrSubprocessUnavailable
	}
	archivePath := filepath.Join(directory, "checkpoint.tar.zst")
	info, err := os.Stat(archivePath)
	if err != nil || info.Size() > maxCheckpointArchiveBytes {
		return ErrSubprocessUnavailable
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		return err
	}
	archiveDigest := sha256.Sum256(archive)
	if int64(len(archive)) != manifest.ArchiveBytes || hex.EncodeToString(archiveDigest[:]) != manifest.ArchiveSHA256 {
		return ErrSubprocessUnavailable
	}
	return writeExclusive(destination, archive)
}

func (s FilesystemCheckpointStore) ReadManifest(ctx context.Context, ref CheckpointRef) (CheckpointManifest, error) {
	if ctx == nil || ctx.Err() != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	directory, err := s.directory(ref)
	if err != nil {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	info, err := os.Stat(filepath.Join(directory, "manifest.json"))
	if err != nil || info.Size() <= 0 || info.Size() > maxCheckpointManifestBytes {
		return CheckpointManifest{}, ErrSubprocessUnavailable
	}
	content, err := os.ReadFile(filepath.Join(directory, "manifest.json"))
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

func (s FilesystemCheckpointStore) Delete(ctx context.Context, ref CheckpointRef) error {
	if ctx == nil || ctx.Err() != nil {
		return ErrSubprocessUnavailable
	}
	directory, err := s.directory(ref)
	if err != nil {
		return err
	}
	return os.RemoveAll(directory)
}

func (s FilesystemCheckpointStore) directory(ref CheckpointRef) (string, error) {
	parts := []string{ref.TenantID, ref.RunID, ref.AttemptID, ref.Generation}
	for _, part := range parts {
		if !checkpointPathPart.MatchString(part) {
			return "", ErrSubprocessUnavailable
		}
	}
	if !checkpointDigest.MatchString(ref.ManifestSHA256) {
		return "", ErrSubprocessUnavailable
	}
	return filepath.Join(s.Root, parts[0], "runs", parts[1], "checkpoints", parts[2], parts[3], ref.ManifestSHA256), nil
}

func writeExclusive(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}
