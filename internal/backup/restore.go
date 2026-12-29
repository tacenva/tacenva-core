package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/tacenva/tacenva-core/entity"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

const (
	restoreManifestName = ".tacenva-restore-pending.json"
	restoreStageDirName = ".tacenva-restore"
	restoreRollbackName = ".tacenva-restore-rollback"

	restoreStatePending   = "pending"
	restoreStateApplied   = "applied"
	restoreStateFailed    = "failed"
	restoreStateCancelled = "cancelled"
)

type restoreManifest struct {
	StagePath      string `json:"stage_path"`
	SotID          string `json:"sot_id"`
	CheckpointName string `json:"checkpoint_name"`
	SHA256         string `json:"sha256"`
	State          string `json:"state"`
}

type restoreJob struct {
	manifestPath string
	stagePath    string
	manifest     restoreManifest
}

func (s *Service) PrepareRestore(checkpointName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil || s.restoreJob != nil {
		return ErrBackupInProgress
	}

	if !validPathComponent(checkpointName) {
		return fmt.Errorf("invalid checkpoint name")
	}

	if !validPathComponent(s.cfg.SotID) {
		return fmt.Errorf("invalid SoT ID")
	}

	active, err := s.repository.HasActive()
	if err != nil {
		return fmt.Errorf("check active backup: %w", err)
	}
	if active {
		return ErrBackupInProgress
	}

	rootPath, err := filepath.Abs(s.cfg.BaseDir)
	if err != nil {
		return fmt.Errorf("resolve storage path: %w", err)
	}

	manifestPath := filepath.Join(rootPath, restoreManifestName)

	if _, err := os.Stat(manifestPath); err == nil {
		return fmt.Errorf("another restore is already pending")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check restore manifest: %w", err)
	}

	checkpoint, err := s.repository.GetByName(checkpointName)
	if err != nil {
		return fmt.Errorf("get checkpoint: %w", err)
	}

	if checkpoint.Status != entity.StatusFinish &&
		checkpoint.Status != entity.StatusRestored {
		return fmt.Errorf("checkpoint is not available for restore")
	}

	archivePath := filepath.Join(
		rootPath,
		"backups",
		checkpointName+".tar.gz",
	)

	if err := verifyArchive(archivePath, checkpoint.SHA256); err != nil {
		return fmt.Errorf("verify checkpoint: %w", err)
	}

	stageParent := filepath.Join(rootPath, restoreStageDirName)

	if err := os.MkdirAll(stageParent, 0700); err != nil {
		return fmt.Errorf("create restore staging directory: %w", err)
	}

	stagePath, err := os.MkdirTemp(stageParent, "restore-*")
	if err != nil {
		return fmt.Errorf("create restore staging area: %w", err)
	}

	cleanup := func() {
		_ = os.RemoveAll(stagePath)
	}

	if err := extractRestoreArchive(
		archivePath,
		stagePath,
		s.cfg.SotID,
	); err != nil {
		cleanup()
		return fmt.Errorf("extract checkpoint: %w", err)
	}

	stagedDBPath := filepath.Join(stagePath, "tacenva.db")
	stagedNodePath := filepath.Join(stagePath, "node", s.cfg.SotID)

	if err := validateSQLite(stagedDBPath); err != nil {
		cleanup()
		return fmt.Errorf("validate restored database: %w", err)
	}

	info, err := os.Stat(stagedNodePath)
	if err != nil {
		cleanup()
		return fmt.Errorf("validate restored node directory: %w", err)
	}
	if !info.IsDir() {
		cleanup()
		return fmt.Errorf("restored node path is not a directory")
	}

	s.restoreJob = &restoreJob{
		manifestPath: manifestPath,
		stagePath:    stagePath,
		manifest: restoreManifest{
			StagePath:      stagePath,
			SotID:          s.cfg.SotID,
			CheckpointName: checkpointName,
			SHA256:         checkpoint.SHA256,
			State:          restoreStatePending,
		},
	}

	return nil
}

func (s *Service) StartRestore() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil {
		return ErrBackupInProgress
	}

	if s.restoreJob == nil {
		return fmt.Errorf("no prepared restore")
	}

	job := s.restoreJob

	if _, err := os.Stat(job.manifestPath); err == nil {
		return fmt.Errorf("another restore is already pending")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check restore manifest: %w", err)
	}

	if err := writeRestoreManifest(job.manifestPath, job.manifest); err != nil {
		return fmt.Errorf("write restore manifest: %w", err)
	}

	if err := s.repository.StartRestore(job.manifest.CheckpointName); err != nil {
		removeErr := os.Remove(job.manifestPath)
		if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return errors.Join(
				fmt.Errorf("start restore: %w", err),
				fmt.Errorf("remove restore manifest: %w", removeErr),
			)
		}

		return fmt.Errorf("start restore: %w", err)
	}

	s.restoreJob = nil

	return nil
}

// ApplyPendingRestore must run before the application opens its database.
func ApplyPendingRestore(rootPath string) error {
	rootPath, err := filepath.Abs(rootPath)
	if err != nil {
		return fmt.Errorf("resolve application path: %w", err)
	}

	manifestPath := filepath.Join(rootPath, restoreManifestName)

	manifest, err := readRestoreManifest(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read restore manifest: %w", err)
	}

	switch manifest.State {
	case restoreStateApplied, restoreStateFailed, restoreStateCancelled:
		// The filesystem operation has already completed.
		// The caller can finalize the checkpoint status separately.
		return nil

	case restoreStatePending:
		// Continue applying the staged restore.

	default:
		return fmt.Errorf("unexpected restore state: %s", manifest.State)
	}

	if !validPathComponent(manifest.SotID) {
		return fmt.Errorf("invalid restore SoT ID")
	}
	if !validPathComponent(manifest.CheckpointName) {
		return fmt.Errorf("invalid restore checkpoint name")
	}

	stagePath, err := filepath.Abs(manifest.StagePath)
	if err != nil {
		return fmt.Errorf("resolve restore staging path: %w", err)
	}

	stageParent := filepath.Join(rootPath, restoreStageDirName)
	if !isPathInside(stageParent, stagePath) {
		return fmt.Errorf("restore staging path is outside staging directory")
	}

	stagedDBPath := filepath.Join(stagePath, "tacenva.db")
	stagedNodePath := filepath.Join(stagePath, "node", manifest.SotID)

	if err := validateSQLite(stagedDBPath); err != nil {
		return fmt.Errorf("validate staged database: %w", err)
	}

	info, err := os.Stat(stagedNodePath)
	if err != nil {
		return fmt.Errorf("validate staged node directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("staged node path is not a directory")
	}

	currentDBPath := filepath.Join(rootPath, "tacenva.db")
	currentNodePath := filepath.Join(rootPath, "node", manifest.SotID)

	rollbackRoot := filepath.Join(rootPath, restoreRollbackName)
	rollbackDBPath := filepath.Join(rollbackRoot, "tacenva.db")
	rollbackNodePath := filepath.Join(rollbackRoot, "node", manifest.SotID)

	if _, err := os.Stat(rollbackRoot); err == nil {
		return fmt.Errorf("restore rollback directory already exists")
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check rollback directory: %w", err)
	}

	if err := os.MkdirAll(rollbackRoot, 0700); err != nil {
		return fmt.Errorf("create rollback directory: %w", err)
	}

	dbMoved := false
	nodeMoved := false
	newDBInstalled := false
	newNodeInstalled := false

	rollback := func() error {
		var rollbackErrors []error

		if newNodeInstalled {
			if err := os.RemoveAll(currentNodePath); err != nil {
				rollbackErrors = append(rollbackErrors, err)
			}
		}

		if newDBInstalled {
			if err := os.Remove(currentDBPath); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				rollbackErrors = append(rollbackErrors, err)
			}
		}

		if nodeMoved {
			if err := movePath(rollbackNodePath, currentNodePath); err != nil {
				rollbackErrors = append(rollbackErrors, err)
			}
		}

		if dbMoved {
			if err := movePath(rollbackDBPath, currentDBPath); err != nil {
				rollbackErrors = append(rollbackErrors, err)
			}
		}

		return errors.Join(rollbackErrors...)
	}

	failRestore := func(cause error) error {
		if rollbackErr := rollback(); rollbackErr != nil {
			return fmt.Errorf(
				"%w; rollback failed: %v",
				cause,
				rollbackErr,
			)
		}

		manifest.State = restoreStateFailed

		if err := writeRestoreManifest(manifestPath, manifest); err != nil {
			return fmt.Errorf(
				"%w; rollback succeeded but failed to update manifest: %v",
				cause,
				err,
			)
		}

		_ = os.RemoveAll(rollbackRoot)
		_ = os.RemoveAll(stagePath)

		return nil
	}

	if err := moveIfExists(currentDBPath, rollbackDBPath); err != nil {
		return failRestore(fmt.Errorf("move current database: %w", err))
	}
	if _, err := os.Stat(rollbackDBPath); err == nil {
		dbMoved = true
	}

	if err := os.MkdirAll(filepath.Dir(rollbackNodePath), 0700); err != nil {
		return failRestore(fmt.Errorf("create rollback node directory: %w", err))
	}

	if err := moveIfExists(currentNodePath, rollbackNodePath); err != nil {
		return failRestore(fmt.Errorf("move current node directory: %w", err))
	}
	if _, err := os.Stat(rollbackNodePath); err == nil {
		nodeMoved = true
	}

	if err := movePath(stagedDBPath, currentDBPath); err != nil {
		return failRestore(fmt.Errorf("install restored database: %w", err))
	}
	newDBInstalled = true

	if err := os.MkdirAll(filepath.Dir(currentNodePath), 0700); err != nil {
		return failRestore(fmt.Errorf("create node directory: %w", err))
	}

	if err := movePath(stagedNodePath, currentNodePath); err != nil {
		return failRestore(fmt.Errorf("install restored node directory: %w", err))
	}
	newNodeInstalled = true

	if err := validateSQLite(currentDBPath); err != nil {
		return failRestore(fmt.Errorf("validate installed database: %w", err))
	}

	manifest.State = restoreStateApplied

	if err := writeRestoreManifest(manifestPath, manifest); err != nil {
		return failRestore(fmt.Errorf("mark restore as applied: %w", err))
	}

	if err := os.RemoveAll(rollbackRoot); err != nil {
		return fmt.Errorf("remove restore rollback directory: %w", err)
	}

	if err := os.RemoveAll(stagePath); err != nil {
		return fmt.Errorf("remove restore staging directory: %w", err)
	}

	return nil
}

// FinishPendingRestore must be called explicitly after the application database
// has been opened. It is not called automatically by this package.
func FinishPendingRestore(repository *Repository, rootPath string) error {
	rootPath, err := filepath.Abs(rootPath)
	if err != nil {
		return fmt.Errorf("resolve application path: %w", err)
	}

	manifestPath := filepath.Join(rootPath, restoreManifestName)

	manifest, err := readRestoreManifest(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read restore manifest: %w", err)
	}

	if !validPathComponent(manifest.CheckpointName) {
		return fmt.Errorf("invalid restore checkpoint name")
	}

	switch manifest.State {
	case restoreStateApplied:
		if err := finishAppliedRestore(repository, manifest); err != nil {
			return fmt.Errorf("finish restore status: %w", err)
		}

	case restoreStateFailed:
		if err := failPendingRestore(repository, manifest); err != nil {
			return fmt.Errorf("update failed restore status: %w", err)
		}

	case restoreStateCancelled:
		if err := repository.CancelRestore(manifest.CheckpointName); err != nil {
			return fmt.Errorf("cancel restore status: %w", err)
		}

		stagePath, err := filepath.Abs(manifest.StagePath)
		if err != nil {
			return fmt.Errorf("resolve restore staging path: %w", err)
		}

		stageParent := filepath.Join(rootPath, restoreStageDirName)
		if !isPathInside(stageParent, stagePath) {
			return fmt.Errorf("restore staging path is outside staging directory")
		}

		if err := os.RemoveAll(stagePath); err != nil {
			return fmt.Errorf("remove restore staging directory: %w", err)
		}

	default:
		return fmt.Errorf("restore has not been applied")
	}

	if err := os.Remove(manifestPath); err != nil {
		return fmt.Errorf("remove restore manifest: %w", err)
	}

	return nil
}

func finishAppliedRestore(
	repository *Repository,
	manifest restoreManifest,
) error {
	checkpoint, err := repository.GetByName(manifest.CheckpointName)

	if errors.Is(err, gorm.ErrRecordNotFound) {
		checkpoint = &entity.Checkpoint{
			CheckpointName: manifest.CheckpointName,
			Status:         entity.StatusRestoring,
			SHA256:         manifest.SHA256,
			CreatedAt:      time.Now().UTC(),
		}

		if err := repository.Create(checkpoint); err != nil {
			return fmt.Errorf("create restored checkpoint: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("get restored checkpoint: %w", err)
	} else if checkpoint.Status != entity.StatusRestoring {
		if err := repository.StartRestore(manifest.CheckpointName); err != nil {
			return fmt.Errorf("mark restored checkpoint as restoring: %w", err)
		}
	}

	if err := repository.FinishRestore(manifest.CheckpointName); err != nil {
		return err
	}

	return nil
}

func failPendingRestore(
	repository *Repository,
	manifest restoreManifest,
) error {
	checkpoint, err := repository.GetByName(manifest.CheckpointName)

	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get checkpoint: %w", err)
	}

	if checkpoint.Status != entity.StatusRestoring {
		return nil
	}

	return repository.FailRestore(manifest.CheckpointName)
}

func readRestoreManifest(manifestPath string) (restoreManifest, error) {
	var manifest restoreManifest

	root, err := os.OpenRoot(filepath.Dir(manifestPath))
	if err != nil {
		return manifest, err
	}
	defer root.Close()

	data, err := root.ReadFile(filepath.Base(manifestPath))
	if err != nil {
		return manifest, err
	}

	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, fmt.Errorf("decode restore manifest: %w", err)
	}

	return manifest, nil
}

func writeRestoreManifest(manifestPath string, manifest restoreManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}

	tmpPath := manifestPath + ".tmp"

	file, err := os.OpenFile(
		tmpPath,
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
		0600,
	)
	if err != nil {
		return err
	}

	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(tmpPath)
		return err
	}

	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmpPath)
		return err
	}

	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	if err := os.Rename(tmpPath, manifestPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}

	return nil
}

func verifyArchive(archivePath, expectedSHA256 string) error {
	if len(expectedSHA256) != sha256.Size*2 {
		return fmt.Errorf("invalid checkpoint SHA-256")
	}

	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()

	hash := sha256.New()

	if _, err := io.Copy(hash, file); err != nil {
		return err
	}

	actual := hex.EncodeToString(hash.Sum(nil))

	if subtle.ConstantTimeCompare(
		[]byte(strings.ToLower(actual)),
		[]byte(strings.ToLower(expectedSHA256)),
	) != 1 {
		return fmt.Errorf("checkpoint checksum mismatch")
	}

	return nil
}

func extractRestoreArchive(
	archivePath string,
	destination string,
	sotID string,
) error {
	file, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer file.Close()

	gzReader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)

	destination, err = filepath.Abs(destination)
	if err != nil {
		return err
	}

	foundDB := false
	foundNode := false

	for {
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}

		name := path.Clean(header.Name)

		if name == "." ||
			path.IsAbs(name) ||
			strings.Contains(name, "\\") ||
			name == ".." ||
			strings.HasPrefix(name, "../") {
			return fmt.Errorf("invalid archive path: %s", header.Name)
		}

		allowed := name == "tacenva.db" ||
			name == "node" ||
			name == "node/"+sotID ||
			strings.HasPrefix(name, "node/"+sotID+"/")

		if !allowed {
			return fmt.Errorf("unexpected archive entry: %s", header.Name)
		}

		targetPath := filepath.Join(
			destination,
			filepath.FromSlash(name),
		)

		if !isPathInside(destination, targetPath) {
			return fmt.Errorf("archive path escapes destination: %s", header.Name)
		}

		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(targetPath, 0700); err != nil {
				return err
			}

			if name == "node/"+sotID {
				foundNode = true
			}

		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(targetPath), 0700); err != nil {
				return err
			}

			out, err := os.OpenFile(
				targetPath,
				os.O_CREATE|os.O_EXCL|os.O_WRONLY,
				0600,
			)
			if err != nil {
				return err
			}

			_, copyErr := io.Copy(out, tarReader)
			closeErr := out.Close()

			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}

			if name == "tacenva.db" {
				foundDB = true
			}

		default:
			return fmt.Errorf("unsupported archive entry type: %s", header.Name)
		}
	}

	if !foundDB {
		return fmt.Errorf("archive does not contain tacenva.db")
	}
	if !foundNode {
		return fmt.Errorf("archive does not contain node/%s", sotID)
	}

	return nil
}

func validateSQLite(databasePath string) error {
	db, err := gorm.Open(
		sqlite.Open(databasePath+"?_busy_timeout=5000"),
		&gorm.Config{
			DisableAutomaticPing: true,
		},
	)
	if err != nil {
		return err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	var result string

	if err := db.Raw("PRAGMA integrity_check").Scan(&result).Error; err != nil {
		return err
	}

	if result != "ok" {
		return fmt.Errorf("SQLite integrity check failed: %s", result)
	}

	return nil
}

func moveIfExists(source, destination string) error {
	_, err := os.Stat(source)

	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	return movePath(source, destination)
}

func movePath(source, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}

	if err := os.Rename(source, destination); err == nil {
		return nil
	}

	info, err := os.Stat(source)
	if err != nil {
		return err
	}

	if info.IsDir() {
		if err := copyDirectory(source, destination); err != nil {
			return err
		}

		return os.RemoveAll(source)
	}

	if err := copyFile(source, destination, info.Mode()); err != nil {
		return err
	}

	return os.Remove(source)
}

func copyDirectory(source, destination string) error {
	return filepath.Walk(source, func(
		currentPath string,
		info os.FileInfo,
		err error,
	) error {
		if err != nil {
			return err
		}

		relativePath, err := filepath.Rel(source, currentPath)
		if err != nil {
			return err
		}

		targetPath := filepath.Join(destination, relativePath)

		if info.IsDir() {
			return os.MkdirAll(targetPath, info.Mode())
		}

		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsupported file type: %s", currentPath)
		}

		return copyFile(currentPath, targetPath, info.Mode())
	})
}

func copyFile(source, destination string, mode os.FileMode) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()

	if err := os.MkdirAll(filepath.Dir(destination), 0700); err != nil {
		return err
	}

	output, err := os.OpenFile(
		destination,
		os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
		mode.Perm(),
	)
	if err != nil {
		return err
	}

	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}

	if err := output.Sync(); err != nil {
		_ = output.Close()
		return err
	}

	return output.Close()
}

func validPathComponent(value string) bool {
	return value != "" &&
		value != "." &&
		value != ".." &&
		!strings.Contains(value, "/") &&
		!strings.Contains(value, "\\") &&
		!strings.Contains(value, ":")
}

func isPathInside(parent, target string) bool {
	relative, err := filepath.Rel(parent, target)
	if err != nil {
		return false
	}

	return relative != "." &&
		relative != ".." &&
		!strings.HasPrefix(relative, ".."+string(os.PathSeparator)) &&
		!filepath.IsAbs(relative)
}

func (s *Service) CancelRestore() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil {
		return ErrBackupInProgress
	}

	// Cancel a restore that has only been prepared.
	if s.restoreJob != nil {
		if err := os.RemoveAll(s.restoreJob.stagePath); err != nil {
			return fmt.Errorf("remove restore staging directory: %w", err)
		}

		s.restoreJob = nil
		return nil
	}

	rootPath, err := filepath.Abs(s.cfg.BaseDir)
	if err != nil {
		return fmt.Errorf("resolve application path: %w", err)
	}

	manifestPath := filepath.Join(rootPath, restoreManifestName)

	manifest, err := readRestoreManifest(manifestPath)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("no pending restore")
	}
	if err != nil {
		return fmt.Errorf("read restore manifest: %w", err)
	}

	switch manifest.State {
	case restoreStatePending:
		// Continue cancellation.

	case restoreStateApplied:
		return fmt.Errorf("restore has already been applied")

	case restoreStateCancelled:
		// Retry unfinished cancellation cleanup.

	case restoreStateFailed:
		return fmt.Errorf("restore has already failed")

	default:
		return fmt.Errorf("unexpected restore state: %s", manifest.State)
	}

	if !validPathComponent(manifest.CheckpointName) {
		return fmt.Errorf("invalid restore checkpoint name")
	}

	stagePath, err := filepath.Abs(manifest.StagePath)
	if err != nil {
		return fmt.Errorf("resolve restore staging path: %w", err)
	}

	stageParent := filepath.Join(rootPath, restoreStageDirName)
	if !isPathInside(stageParent, stagePath) {
		return fmt.Errorf("restore staging path is outside staging directory")
	}

	// Mark the manifest first so startup will never apply this restore.
	manifest.State = restoreStateCancelled

	if err := writeRestoreManifest(manifestPath, manifest); err != nil {
		return fmt.Errorf("mark restore as cancelled: %w", err)
	}

	if err := s.repository.CancelRestore(manifest.CheckpointName); err != nil {
		return fmt.Errorf("cancel checkpoint restore: %w", err)
	}

	if err := os.RemoveAll(stagePath); err != nil {
		return fmt.Errorf("remove restore staging directory: %w", err)
	}

	if err := os.Remove(manifestPath); err != nil {
		return fmt.Errorf("remove restore manifest: %w", err)
	}

	return nil
}
