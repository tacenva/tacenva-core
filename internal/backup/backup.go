package backup

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tacenva/tacenva-core/config"
	"github.com/tacenva/tacenva-core/entity"
	"github.com/tacenva/tacenva-core/snapshot"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

var (
	ErrBackupInProgress      = errors.New("backup already in progress")
	ErrRestoreNotPending     = errors.New("restore is not pending")
	ErrRestoreAlreadyApplied = errors.New("restore has already been applied")
)

type Service struct {
	mu sync.Mutex

	rootPath    string
	sotID       string
	repository  *Repository
	coordinator *snapshot.Coordinator
	job         *backupJob
	restoreJob  *restoreJob
}

type backupJob struct {
	checkpointName string
	snapshotPath   string
	tempPath       string
	outputPath     string
	finalPath      string
}

type tableData struct {
	name     string
	sql      string
	columns  []string
	pk       []string
	rows     []map[string]any
	selected map[string]bool
}

type foreignKey struct {
	child  string
	parent string
	from   []string
	to     []string
}

type foreignKeyPart struct {
	id    int
	seq   int
	table string
	from  string
	to    string
}

func NewService(
	repository *Repository,
	storageRootPath string,
	sotID string,
	coordinator *snapshot.Coordinator,
) (*Service, error) {
	db := repository.db

	if err := db.AutoMigrate(&entity.Checkpoint{}); err != nil {
		return nil, fmt.Errorf("migrate backup database: %w", err)
	}

	if err := db.Exec(`
		CREATE UNIQUE INDEX IF NOT EXISTS idx_checkpoint_one_active
		ON checkpoints (status)
		WHERE status IN ('prepare', 'running')
	`).Error; err != nil {
		return nil, fmt.Errorf("create backup active index: %w", err)
	}

	if err := repository.RecoverUnfinished(); err != nil {
		return nil, fmt.Errorf("recover unfinished checkpoints: %w", err)
	}

	service := &Service{
		repository:  repository,
		rootPath:    storageRootPath,
		sotID:       sotID,
		coordinator: coordinator,
	}

	return service, nil
}

func (s *Service) Prepare() error {
	rootPath, err := filepath.Abs(s.rootPath)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil || s.restoreJob != nil {
		return ErrBackupInProgress
	}

	active, err := s.repository.HasActive()
	if err != nil {
		return err
	}

	if active {
		return ErrBackupInProgress
	}

	appDBPath := filepath.Join(rootPath, config.AppDBFileName)

	info, err := os.Stat(appDBPath)
	if err != nil {
		return fmt.Errorf("database file: %w", err)
	}

	if !info.Mode().IsRegular() {
		return fmt.Errorf("database path is not a regular file")
	}

	nodeSource := filepath.Join(
		rootPath,
		config.NodeDirName,
		s.sotID,
	)

	nodeInfo, err := os.Stat(nodeSource)
	if err != nil {
		return fmt.Errorf("node directory: %w", err)
	}

	if !nodeInfo.IsDir() {
		return fmt.Errorf("node path is not a directory")
	}

	s.coordinator.BeginSnapshot()
	defer s.coordinator.EndSnapshot()

	snapshotPath, err := createSnapshot(appDBPath)
	if err != nil {
		return err
	}

	checkpointName := time.Now().UTC().Format(
		"20060102T150405.000000000Z",
	)

	checkpoint := &entity.Checkpoint{
		CheckpointName: checkpointName,
		Status:         entity.StatusPrepare,
		CreatedAt:      time.Now().UTC(),
	}

	if err := s.repository.Create(checkpoint); err != nil {
		_ = os.Remove(snapshotPath)
		return fmt.Errorf("create checkpoint: %w", err)
	}

	backupRoot := filepath.Join(rootPath, "backups")

	if err := os.MkdirAll(backupRoot, 0755); err != nil {
		_ = os.Remove(snapshotPath)
		_ = s.repository.Fail(checkpointName)
		return fmt.Errorf("create backups directory: %w", err)
	}

	tempPath, err := os.MkdirTemp(backupRoot, ".backup-*")
	if err != nil {
		_ = os.Remove(snapshotPath)
		_ = s.repository.Fail(checkpointName)
		return fmt.Errorf("create temporary backup directory: %w", err)
	}

	nodeDestination := filepath.Join(
		tempPath,
		config.NodeDirName,
		s.sotID,
	)

	if err := copyDir(nodeSource, nodeDestination); err != nil {
		_ = os.RemoveAll(tempPath)
		_ = os.Remove(snapshotPath)
		_ = s.repository.Fail(checkpointName)
		return fmt.Errorf("copy node directory: %w", err)
	}

	outputPath := filepath.Join(tempPath, config.AppDBFileName)
	finalPath := filepath.Join(
		backupRoot,
		checkpointName+".tar.gz",
	)

	s.job = &backupJob{
		checkpointName: checkpointName,
		snapshotPath:   snapshotPath,
		tempPath:       tempPath,
		outputPath:     outputPath,
		finalPath:      finalPath,
	}

	return nil
}

func (s *Service) StartBackup() (string, error) {
	s.mu.Lock()

	if s.job == nil {
		s.mu.Unlock()
		return "", fmt.Errorf("no prepared backup")
	}

	if s.restoreJob != nil {
		s.mu.Unlock()
		return "", ErrBackupInProgress
	}

	job := *s.job

	if err := s.repository.Start(job.checkpointName); err != nil {
		s.mu.Unlock()
		return "", err
	}

	s.job = nil
	s.mu.Unlock()

	go func() {
		defer os.Remove(job.snapshotPath)

		archiveTempPath := job.finalPath + ".tmp"

		fail := func(err error) {
			log.Printf("[BACKUP] Failed: %v", err)

			if removeErr := os.RemoveAll(job.tempPath); removeErr != nil {
				log.Printf("[BACKUP] Failed to remove temporary directory: %v", removeErr)
			}

			if removeErr := os.Remove(archiveTempPath); removeErr != nil &&
				!errors.Is(removeErr, os.ErrNotExist) {
				log.Printf("[BACKUP] Failed to remove temporary archive: %v", removeErr)
			}

			if updateErr := s.repository.Fail(job.checkpointName); updateErr != nil {
				log.Printf("[BACKUP] Failed to update checkpoint: %v", updateErr)
			}
		}

		if err := runBackup(
			job.snapshotPath,
			job.outputPath,
			s.sotID,
		); err != nil {
			fail(err)
			return
		}

		if err := createArchive(job.tempPath, archiveTempPath); err != nil {
			fail(fmt.Errorf("create archive: %w", err))
			return
		}

		hash, err := calculateSHA256(archiveTempPath)
		if err != nil {
			fail(fmt.Errorf("calculate SHA-256: %w", err))
			return
		}

		if err := os.Rename(archiveTempPath, job.finalPath); err != nil {
			fail(fmt.Errorf("move backup archive: %w", err))
			return
		}

		if err := os.RemoveAll(job.tempPath); err != nil {
			log.Printf("[BACKUP] Failed to remove temporary directory: %v", err)
		}

		if err := s.repository.Finish(job.checkpointName, hash); err != nil {
			log.Printf("[BACKUP] Failed to update checkpoint: %v", err)
			return
		}

		log.Printf(
			"[BACKUP] Completed: %s (SHA-256: %s)",
			job.finalPath,
			hash,
		)
	}()

	return job.finalPath, nil
}

func createArchive(sourceDir, outputPath string) error {
	output, err := os.OpenFile(
		outputPath,
		os.O_CREATE|os.O_EXCL|os.O_WRONLY,
		0600,
	)
	if err != nil {
		return err
	}

	gzipWriter := gzip.NewWriter(output)
	tarWriter := tar.NewWriter(gzipWriter)

	var archiveErr error

	err = filepath.WalkDir(sourceDir, func(
		path string,
		entry fs.DirEntry,
		walkErr error,
	) error {
		if walkErr != nil {
			return walkErr
		}

		if path == sourceDir {
			return nil
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil
		}

		relativePath, err := filepath.Rel(sourceDir, path)
		if err != nil {
			return err
		}

		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}

		header.Name = filepath.ToSlash(relativePath)

		if err := tarWriter.WriteHeader(header); err != nil {
			return err
		}

		if entry.IsDir() {
			return nil
		}

		file, err := os.Open(path)
		if err != nil {
			return err
		}

		_, copyErr := io.Copy(tarWriter, file)
		closeErr := file.Close()

		if copyErr != nil {
			return copyErr
		}

		return closeErr
	})

	if err != nil {
		archiveErr = err
	}

	if closeErr := tarWriter.Close(); archiveErr == nil && closeErr != nil {
		archiveErr = closeErr
	}

	if closeErr := gzipWriter.Close(); archiveErr == nil && closeErr != nil {
		archiveErr = closeErr
	}

	if closeErr := output.Close(); archiveErr == nil && closeErr != nil {
		archiveErr = closeErr
	}

	if archiveErr != nil {
		_ = os.Remove(outputPath)
		return archiveErr
	}

	return nil
}

func calculateSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()

	hash := sha256.New()

	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (s *Service) GetStatus() (string, error) {
	checkpoint, err := s.repository.GetLatest()
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "No backup process running", nil
	}
	if err != nil {
		return "", err
	}

	return checkpoint.Status, nil
}

func createSnapshot(appDBPath string) (string, error) {
	tempFile, err := os.CreateTemp("", "tacenva-snapshot-*.db")
	if err != nil {
		return "", err
	}

	snapshotPath := tempFile.Name()

	if err := tempFile.Close(); err != nil {
		_ = os.Remove(snapshotPath)
		return "", err
	}

	if err := os.Remove(snapshotPath); err != nil {
		return "", err
	}

	db, err := gorm.Open(
		sqlite.Open(appDBPath),
		&gorm.Config{},
	)
	if err != nil {
		return "", fmt.Errorf("open original database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return "", err
	}
	defer sqlDB.Close()

	if err := db.Exec("VACUUM INTO ?", snapshotPath).Error; err != nil {
		_ = os.Remove(snapshotPath)
		return "", fmt.Errorf("create database snapshot: %w", err)
	}

	return snapshotPath, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}

		target := filepath.Join(dst, rel)

		info, err := entry.Info()
		if err != nil {
			return err
		}

		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}

		if !info.Mode().IsRegular() {
			return nil
		}

		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}

		source, err := os.Open(path)
		if err != nil {
			return err
		}

		destination, err := os.OpenFile(
			target,
			os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
			info.Mode().Perm(),
		)
		if err != nil {
			_ = source.Close()
			return err
		}

		_, copyErr := io.Copy(destination, source)
		sourceCloseErr := source.Close()
		destinationCloseErr := destination.Close()

		if copyErr != nil {
			return copyErr
		}
		if sourceCloseErr != nil {
			return sourceCloseErr
		}

		return destinationCloseErr
	})
}

func runBackup(
	snapshotPath string,
	outputPath string,
	sotID string,
) error {
	sourceDB, err := gorm.Open(
		sqlite.Open(snapshotPath),
		&gorm.Config{},
	)
	if err != nil {
		return fmt.Errorf("open snapshot: %w", err)
	}

	sourceSQLDB, err := sourceDB.DB()
	if err != nil {
		return err
	}
	defer sourceSQLDB.Close()
	sourceSQLDB.SetMaxOpenConns(1)

	outputDB, err := gorm.Open(
		sqlite.Open(outputPath),
		&gorm.Config{},
	)
	if err != nil {
		return fmt.Errorf("open output database: %w", err)
	}

	outputSQLDB, err := outputDB.DB()
	if err != nil {
		return err
	}
	defer outputSQLDB.Close()
	outputSQLDB.SetMaxOpenConns(1)

	if err := outputDB.Exec("PRAGMA foreign_keys = OFF").Error; err != nil {
		return err
	}

	tables, err := loadTables(sourceDB)
	if err != nil {
		return err
	}

	foreignKeys, err := loadForeignKeys(sourceDB, tables)
	if err != nil {
		return err
	}

	if err := selectSotRecords(tables, foreignKeys, sotID); err != nil {
		return err
	}

	if err := selectAdditionalTables(
		tables,
		"vaults",
		"vault_accesses",
	); err != nil {
		return err
	}

	if err := writeBackup(sourceDB, outputDB, tables); err != nil {
		return err
	}

	var integrity string
	if err := outputDB.Raw("PRAGMA integrity_check").Row().Scan(&integrity); err != nil {
		return err
	}

	if integrity != "ok" {
		return fmt.Errorf("backup integrity check failed: %s", integrity)
	}

	return nil
}

func selectAdditionalTables(
	tables map[string]*tableData,
	tableNames ...string,
) error {
	for _, name := range tableNames {
		table := tables[name]
		if table == nil {
			return fmt.Errorf("table %s not found", name)
		}

		for _, record := range table.rows {
			table.selected[recordKey(table, record)] = true
		}
	}

	return nil
}

func loadTables(db *gorm.DB) (map[string]*tableData, error) {
	rows, err := db.Raw(`
		SELECT name, sql
		FROM sqlite_master
		WHERE type = 'table'
		  AND name NOT LIKE 'sqlite_%'
		  AND sql IS NOT NULL
		ORDER BY name
	`).Rows()
	if err != nil {
		return nil, err
	}

	tables := make(map[string]*tableData)

	for rows.Next() {
		var name, createSQL string

		if err := rows.Scan(&name, &createSQL); err != nil {
			rows.Close()
			return nil, err
		}

		tables[name] = &tableData{
			name:     name,
			sql:      createSQL,
			selected: make(map[string]bool),
		}
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, table := range tables {
		if err := loadTableData(db, table); err != nil {
			return nil, err
		}
	}

	return tables, nil
}

func loadTableData(db *gorm.DB, table *tableData) error {
	rows, err := db.Raw(
		"PRAGMA table_info(" + quoteIdentifier(table.name) + ")",
	).Rows()
	if err != nil {
		return err
	}

	type primaryKeyColumn struct {
		name  string
		order int
	}

	var primaryKeys []primaryKeyColumn

	for rows.Next() {
		var (
			cid          int
			name         string
			columnType   string
			notNull      int
			defaultValue any
			pkOrder      int
		)

		if err := rows.Scan(
			&cid,
			&name,
			&columnType,
			&notNull,
			&defaultValue,
			&pkOrder,
		); err != nil {
			rows.Close()
			return err
		}

		table.columns = append(table.columns, name)

		if pkOrder > 0 {
			primaryKeys = append(primaryKeys, primaryKeyColumn{
				name:  name,
				order: pkOrder,
			})
		}
	}

	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	sort.Slice(primaryKeys, func(i, j int) bool {
		return primaryKeys[i].order < primaryKeys[j].order
	})

	for _, column := range primaryKeys {
		table.pk = append(table.pk, column.name)
	}

	dataRows, err := db.Table(table.name).Rows()
	if err != nil {
		return err
	}
	defer dataRows.Close()

	columns, err := dataRows.Columns()
	if err != nil {
		return err
	}

	for dataRows.Next() {
		values := make([]any, len(columns))
		destinations := make([]any, len(columns))

		for i := range values {
			destinations[i] = &values[i]
		}

		if err := dataRows.Scan(destinations...); err != nil {
			return err
		}

		record := make(map[string]any, len(columns))
		for i, column := range columns {
			record[column] = values[i]
		}

		table.rows = append(table.rows, record)
	}

	return dataRows.Err()
}

func loadForeignKeys(
	db *gorm.DB,
	tables map[string]*tableData,
) ([]foreignKey, error) {
	var result []foreignKey

	for _, table := range tables {
		rows, err := db.Raw(
			"PRAGMA foreign_key_list(" + quoteIdentifier(table.name) + ")",
		).Rows()
		if err != nil {
			return nil, err
		}

		parts := make(map[int][]foreignKeyPart)

		for rows.Next() {
			var part foreignKeyPart
			var onUpdate, onDelete, match string

			if err := rows.Scan(
				&part.id,
				&part.seq,
				&part.table,
				&part.from,
				&part.to,
				&onUpdate,
				&onDelete,
				&match,
			); err != nil {
				rows.Close()
				return nil, err
			}

			parts[part.id] = append(parts[part.id], part)
		}

		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()

		for _, group := range parts {
			sort.Slice(group, func(i, j int) bool {
				return group[i].seq < group[j].seq
			})

			if len(group) == 0 {
				continue
			}

			parent := tables[group[0].table]
			if parent == nil {
				continue
			}

			fk := foreignKey{
				child:  table.name,
				parent: parent.name,
			}

			for _, part := range group {
				fk.from = append(fk.from, part.from)
				fk.to = append(fk.to, part.to)
			}

			if len(fk.to) > 0 && fk.to[0] == "" {
				fk.to = append([]string(nil), parent.pk...)
			}

			if len(fk.from) != len(fk.to) || len(fk.from) == 0 {
				continue
			}

			result = append(result, fk)
		}
	}

	return result, nil
}

func selectSotRecords(
	tables map[string]*tableData,
	foreignKeys []foreignKey,
	sotID string,
) error {
	accessGroups := tables["access_groups"]
	if accessGroups == nil {
		return fmt.Errorf("access_groups table not found")
	}

	for _, table := range tables {
		for _, record := range table.rows {
			if table.name == "access_groups" {
				if equalValue(record["sot_id"], sotID) {
					table.selected[recordKey(table, record)] = true
				}
				continue
			}

			for column, value := range record {
				if strings.EqualFold(column, "sot_id") &&
					equalValue(value, sotID) {
					table.selected[recordKey(table, record)] = true
					break
				}
			}
		}
	}

	if len(accessGroups.selected) == 0 {
		return fmt.Errorf("no access_groups found for SoT %s", sotID)
	}

	changed := true

	for changed {
		changed = false

		for _, fk := range foreignKeys {
			child := tables[fk.child]
			parent := tables[fk.parent]

			if child == nil || parent == nil {
				continue
			}

			for _, childRecord := range child.rows {
				if !belongsToSot(childRecord, sotID) {
					continue
				}

				for _, parentRecord := range parent.rows {
					if !parent.selected[recordKey(parent, parentRecord)] {
						continue
					}

					if foreignKeyMatches(childRecord, parentRecord, fk) {
						key := recordKey(child, childRecord)
						if !child.selected[key] {
							child.selected[key] = true
							changed = true
						}
						break
					}
				}
			}

			for _, childRecord := range child.rows {
				if !child.selected[recordKey(child, childRecord)] {
					continue
				}

				for _, parentRecord := range parent.rows {
					if !foreignKeyMatches(childRecord, parentRecord, fk) {
						continue
					}

					key := recordKey(parent, parentRecord)
					if !parent.selected[key] {
						parent.selected[key] = true
						changed = true
					}
					break
				}
			}
		}
	}

	return nil
}

func belongsToSot(record map[string]any, sotID string) bool {
	for column, value := range record {
		if strings.EqualFold(column, "sot_id") {
			return equalValue(value, sotID)
		}
	}

	return true
}

func foreignKeyMatches(
	childRecord map[string]any,
	parentRecord map[string]any,
	fk foreignKey,
) bool {
	for i := range fk.from {
		childValue, childExists := childRecord[fk.from[i]]
		parentValue, parentExists := parentRecord[fk.to[i]]

		if !childExists || !parentExists {
			return false
		}

		if !equalValue(childValue, parentValue) {
			return false
		}
	}

	return true
}

func writeBackup(
	sourceDB *gorm.DB,
	outputDB *gorm.DB,
	tables map[string]*tableData,
) error {
	var tableNames []string

	for name, table := range tables {
		if len(table.selected) > 0 {
			tableNames = append(tableNames, name)
		}
	}

	sort.Strings(tableNames)

	for _, name := range tableNames {
		if err := outputDB.Exec(tables[name].sql).Error; err != nil {
			return fmt.Errorf("create table %s: %w", name, err)
		}
	}

	for _, name := range tableNames {
		table := tables[name]

		columns := make([]string, len(table.columns))
		placeholders := make([]string, len(table.columns))

		for i, column := range table.columns {
			columns[i] = quoteIdentifier(column)
			placeholders[i] = "?"
		}

		query := fmt.Sprintf(
			"INSERT INTO %s (%s) VALUES (%s)",
			quoteIdentifier(name),
			strings.Join(columns, ", "),
			strings.Join(placeholders, ", "),
		)

		err := outputDB.Transaction(func(tx *gorm.DB) error {
			for _, record := range table.rows {
				if !table.selected[recordKey(table, record)] {
					continue
				}

				values := make([]any, len(table.columns))
				for i, column := range table.columns {
					values[i] = record[column]
				}

				if err := tx.Exec(query, values...).Error; err != nil {
					return fmt.Errorf("insert into %s: %w", name, err)
				}
			}

			return nil
		})

		if err != nil {
			return err
		}
	}

	var indexes []struct {
		Name  string
		Table string `gorm:"column:tbl_name"`
		SQL   string
	}

	if err := sourceDB.Raw(`
		SELECT name, tbl_name, sql
		FROM sqlite_master
		WHERE type = 'index'
		  AND sql IS NOT NULL
		ORDER BY name
	`).Scan(&indexes).Error; err != nil {
		return err
	}

	for _, index := range indexes {
		table := tables[index.Table]
		if table == nil || len(table.selected) == 0 {
			continue
		}

		if err := outputDB.Exec(index.SQL).Error; err != nil {
			return fmt.Errorf("create index %s: %w", index.Name, err)
		}
	}

	return nil
}

func recordKey(table *tableData, record map[string]any) string {
	values := make([]any, 0)

	if len(table.pk) > 0 {
		for _, column := range table.pk {
			values = append(values, record[column])
		}
	} else {
		for _, column := range table.columns {
			values = append(values, record[column])
		}
	}

	encoded, _ := json.Marshal(values)
	return string(encoded)
}

func equalValue(a, b any) bool {
	aJSON, errA := json.Marshal(a)
	bJSON, errB := json.Marshal(b)

	return errA == nil &&
		errB == nil &&
		string(aJSON) == string(bJSON)
}

func quoteIdentifier(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func (s *Service) List(
	startDate *time.Time,
	endDate *time.Time,
) ([]entity.Checkpoint, error) {
	return s.repository.List(startDate, endDate)
}

func (s *Service) DeleteCheckpoint(checkpointName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.job != nil && s.job.checkpointName == checkpointName {
		return fmt.Errorf("checkpoint is still active")
	}

	if s.restoreJob != nil &&
		s.restoreJob.manifest.CheckpointName == checkpointName {
		return fmt.Errorf("checkpoint is still active")
	}

	checkpoint, err := s.repository.GetByName(checkpointName)
	if err != nil {
		return err
	}

	if checkpoint.Status == entity.StatusPrepare ||
		checkpoint.Status == entity.StatusRunning ||
		checkpoint.Status == entity.StatusRestoring {
		return fmt.Errorf("checkpoint is still active")
	}

	backupPath := filepath.Join(
		s.rootPath,
		"backups",
		checkpointName+".tar.gz",
	)

	if err := os.Remove(backupPath); err != nil &&
		!errors.Is(err, os.ErrNotExist) {
		return err
	}

	return s.repository.Delete(checkpointName)
}
