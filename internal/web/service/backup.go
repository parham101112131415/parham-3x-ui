package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"golang.org/x/crypto/scrypt"
)

// Restore points (items 3+16): every destructive import first snapshots the
// current database into a restore-points directory next to the DB file, so a
// failed import/restart can roll back and the user can later roll back to any
// kept snapshot by hand. The newest maxRestorePoints snapshots are kept.

const maxRestorePoints = 10

// backupMu serializes snapshot/import/rollback/merge so two of them can never
// interleave a database swap. Internal helpers assume the caller holds it.
var backupMu sync.Mutex

// importRestartXray is a test seam: production restarts Xray for real.
var importRestartXray = func(s *ServerService) error { return s.RestartXrayService() }

type RestorePoint struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"` // unix milli
	Size      int64  `json:"size"`
	Reason    string `json:"reason"`
	Kind      string `json:"kind"` // sqlite | postgres
}

type restorePointMeta struct {
	CreatedAt int64  `json:"createdAt"`
	Reason    string `json:"reason"`
	Kind      string `json:"kind"`
}

var restorePointIDPattern = regexp.MustCompile(`^rp-[0-9]+-[a-z0-9-]+$`)

func restorePointsDir() string {
	return filepath.Join(filepath.Dir(config.GetDBPath()), "restore-points")
}

func sanitizeRestoreReason(reason string) string {
	reason = strings.ToLower(strings.TrimSpace(reason))
	var b strings.Builder
	for _, r := range reason {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "manual"
	}
	if len(out) > 40 {
		out = strings.Trim(out[:40], "-")
	}
	return out
}

func restorePointExt(kind string) string {
	if kind == "postgres" {
		return ".dump"
	}
	return ".db"
}

// createRestorePointLocked snapshots the live database. Caller holds backupMu
// and the database must still be open (SQLite backup reads through the pool).
func (s *ServerService) createRestorePointLocked(reason string) (*RestorePoint, error) {
	dir := restorePointsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, common.NewErrorf("create restore-points directory: %v", err)
	}
	kind := "sqlite"
	if database.IsPostgres() {
		kind = "postgres"
	}
	now := time.Now()
	id := fmt.Sprintf("rp-%d-%s", now.UnixNano(), sanitizeRestoreReason(reason))
	dataPath := filepath.Join(dir, id+restorePointExt(kind))
	if kind == "postgres" {
		data, err := s.GetDb()
		if err != nil {
			return nil, common.NewErrorf("snapshot current database before import: %v", err)
		}
		if err := os.WriteFile(dataPath, data, 0o600); err != nil {
			return nil, common.NewErrorf("write restore point: %v", err)
		}
	} else {
		if err := database.BackupSQLite(dataPath); err != nil {
			return nil, common.NewErrorf("snapshot current database before import: %v", err)
		}
		_ = os.Chmod(dataPath, 0o600)
	}
	meta := restorePointMeta{CreatedAt: now.UnixMilli(), Reason: reason, Kind: kind}
	raw, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, id+".json"), raw, 0o600); err != nil {
		_ = os.Remove(dataPath)
		return nil, common.NewErrorf("write restore point metadata: %v", err)
	}
	info, err := os.Stat(dataPath)
	if err != nil {
		return nil, err
	}
	rp := &RestorePoint{ID: id, CreatedAt: meta.CreatedAt, Size: info.Size(), Reason: reason, Kind: kind}
	pruneRestorePointsLocked()
	return rp, nil
}

// CreateRestorePoint takes a manual snapshot (item 16).
func (s *ServerService) CreateRestorePoint(reason string) (*RestorePoint, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	if strings.TrimSpace(reason) == "" {
		reason = "manual"
	}
	return s.createRestorePointLocked(reason)
}

func listRestorePointsLocked() ([]*RestorePoint, error) {
	dir := restorePointsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []*RestorePoint{}, nil
		}
		return nil, err
	}
	out := []*RestorePoint{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !restorePointIDPattern.MatchString(id) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var meta restorePointMeta
		if err := json.Unmarshal(raw, &meta); err != nil {
			continue
		}
		info, err := os.Stat(filepath.Join(dir, id+restorePointExt(meta.Kind)))
		if err != nil {
			continue // orphaned metadata; data file gone
		}
		out = append(out, &RestorePoint{
			ID: id, CreatedAt: meta.CreatedAt, Size: info.Size(),
			Reason: meta.Reason, Kind: meta.Kind,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// ListRestorePoints returns snapshots newest first.
func (s *ServerService) ListRestorePoints() ([]*RestorePoint, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	return listRestorePointsLocked()
}

func pruneRestorePointsLocked() {
	points, err := listRestorePointsLocked()
	if err != nil || len(points) <= maxRestorePoints {
		return
	}
	for _, rp := range points[maxRestorePoints:] {
		_ = os.Remove(filepath.Join(restorePointsDir(), rp.ID+restorePointExt(rp.Kind)))
		_ = os.Remove(filepath.Join(restorePointsDir(), rp.ID+".json"))
	}
}

// restorePointPath validates the id and returns the snapshot data path.
func restorePointPath(id string) (string, *RestorePoint, error) {
	if !restorePointIDPattern.MatchString(id) {
		return "", nil, common.NewError("invalid restore point id")
	}
	points, err := listRestorePointsLocked()
	if err != nil {
		return "", nil, err
	}
	for _, rp := range points {
		if rp.ID == id {
			return filepath.Join(restorePointsDir(), id+restorePointExt(rp.Kind)), rp, nil
		}
	}
	return "", nil, common.NewError("restore point not found")
}

// DeleteRestorePoint removes one snapshot.
func (s *ServerService) DeleteRestorePoint(id string) error {
	backupMu.Lock()
	defer backupMu.Unlock()
	path, _, err := restorePointPath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return os.Remove(filepath.Join(restorePointsDir(), id+".json"))
}

// RollbackRestorePoint restores a snapshot. The current database is itself
// snapshotted first (reason pre-rollback), so a rollback can be undone. The
// snapshot is this machine's own database, so host settings are restored
// exactly as they were (keepHostSettings=false).
func (s *ServerService) RollbackRestorePoint(id string) error {
	backupMu.Lock()
	defer backupMu.Unlock()
	path, _, err := restorePointPath(id)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.importDBLocked(bytesFile{bytes.NewReader(data)}, importOptions{
		keepHostSettings: false,
		reason:           "pre-rollback",
	})
}

// ---- Password-encrypted backup (item 29) ----
//
// Format: magic "PXUIENC1" | salt(16) | nonce(12) | AES-256-GCM ciphertext.
// Key = scrypt(password, salt, N=32768, r=8, p=1, 32). The magic+salt+nonce
// header is the GCM additional data, so tampering with it fails decryption.
// A wrong password and a corrupted file are indistinguishable by design and
// reported as one clear error.

const (
	encryptedBackupMagic = "PXUIENC1"
	scryptN              = 32768
	scryptR              = 8
	scryptP              = 1
)

func encryptBackup(data []byte, password string) ([]byte, error) {
	if password == "" {
		return nil, common.NewError("a password is required for an encrypted backup")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	header := append([]byte(encryptedBackupMagic), salt...)
	header = append(header, nonce...)
	return gcm.Seal(header, nonce, data, header), nil
}

func isEncryptedBackup(header []byte) bool {
	return bytes.HasPrefix(header, []byte(encryptedBackupMagic))
}

func decryptBackup(data []byte, password string) ([]byte, error) {
	if !isEncryptedBackup(data) {
		return nil, common.NewError("this file is not a password-encrypted backup")
	}
	if password == "" {
		return nil, common.NewError("this backup is password-encrypted; enter its password to import it")
	}
	headerLen := len(encryptedBackupMagic) + 16 + 12
	if len(data) <= headerLen {
		return nil, common.NewError("encrypted backup file is truncated or corrupt")
	}
	header := data[:headerLen]
	salt := header[len(encryptedBackupMagic) : len(encryptedBackupMagic)+16]
	nonce := header[len(encryptedBackupMagic)+16:]
	key, err := scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, data[headerLen:], header)
	if err != nil {
		return nil, common.NewError("wrong password, or the encrypted backup file is corrupt")
	}
	return plain, nil
}

// GetEncryptedDb exports the database encrypted with password (AES-256-GCM).
func (s *ServerService) GetEncryptedDb(password string) ([]byte, string, error) {
	data, err := s.GetDb()
	if err != nil {
		return nil, "", err
	}
	enc, err := encryptBackup(data, password)
	if err != nil {
		return nil, "", err
	}
	return enc, s.BackupFilename("") + ".enc", nil
}

// readUploadBytes drains an uploaded file, decrypting it first when it is a
// password-encrypted backup. Plain uploads pass through unchanged.
func readUploadBytes(file multipart.File, password string) ([]byte, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	if isEncryptedBackup(data) {
		return decryptBackup(data, password)
	}
	return data, nil
}

// rollbackToSnapshotLocked re-imports a snapshot without taking another one
// and without attempting a further rollback. Caller holds backupMu.
func (s *ServerService) rollbackToSnapshotLocked(rp *RestorePoint) error {
	path := filepath.Join(restorePointsDir(), rp.ID+restorePointExt(rp.Kind))
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.importDBLocked(bytesFile{bytes.NewReader(data)}, importOptions{
		keepHostSettings: false,
		skipSnapshot:     true,
		isRollback:       true,
	})
}
