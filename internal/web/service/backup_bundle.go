package service

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
)

// Migration bundle (item 4): a zip holding the database, every cert/key file
// the settings and inbound stream settings reference, and a manifest.
// Importing it on a new panel restores the database (through the safe-import
// path, so a restore point is taken first), puts the cert/key files back, and
// optionally rewrites every address to the new server's public IP.

const (
	bundleFormat        = "parham-3x-ui-bundle"
	bundleFormatVersion = 1
	maxBundleEntries    = 256
	maxBundleFileSize   = 1 << 30 // 1 GiB per entry, database included
)

type bundleCert struct {
	OriginalPath string `json:"originalPath"`
	ZipPath      string `json:"zipPath,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Size         int64  `json:"size,omitempty"`
	Missing      bool   `json:"missing,omitempty"` // referenced but not on disk at export
}

type bundleManifest struct {
	Format        string       `json:"format"`
	FormatVersion int          `json:"formatVersion"`
	PanelVersion  string       `json:"panelVersion"`
	CreatedAt     int64        `json:"createdAt"` // unix milli
	DBKind        string       `json:"dbKind"`    // sqlite | postgres
	DBFile        string       `json:"dbFile"`
	Certs         []bundleCert `json:"certs"`
}

// referencedCertFiles collects cert/key paths from panel settings
// (web/sub cert+key) and every inbound's stream settings
// (certificateFile/keyFile, at any nesting depth).
func (s *ServerService) referencedCertFiles() []string {
	set := map[string]bool{}
	add := func(p string) {
		if p = strings.TrimSpace(p); p != "" {
			set[p] = true
		}
	}
	for _, get := range []func() (string, error){
		s.settingService.GetCertFile, s.settingService.GetKeyFile,
		s.settingService.GetSubCertFile, s.settingService.GetSubKeyFile,
	} {
		if v, err := get(); err == nil {
			add(v)
		}
	}
	if inbounds, err := s.inboundService.GetAllInbounds(); err == nil {
		for _, ib := range inbounds {
			for _, f := range collectCertKeyFiles(ib.StreamSettings) {
				add(f)
			}
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// collectCertKeyFiles walks stream-settings JSON for certificateFile/keyFile.
func collectCertKeyFiles(streamSettings string) []string {
	var parsed any
	if err := json.Unmarshal([]byte(strings.TrimSpace(streamSettings)), &parsed); err != nil {
		return nil
	}
	var out []string
	var walk func(node any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			for key, val := range v {
				if key == "certificateFile" || key == "keyFile" {
					if p, ok := val.(string); ok && strings.TrimSpace(p) != "" {
						out = append(out, strings.TrimSpace(p))
					}
				}
				walk(val)
			}
		case []any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(parsed)
	return out
}

// ExportBundle builds the migration zip and returns it with a filename.
func (s *ServerService) ExportBundle() ([]byte, string, error) {
	dbData, err := s.GetDb()
	if err != nil {
		return nil, "", err
	}
	kind, dbFile := "sqlite", "x-ui.db"
	if database.IsPostgres() {
		kind, dbFile = "postgres", "x-ui.dump"
	}
	manifest := bundleManifest{
		Format: bundleFormat, FormatVersion: bundleFormatVersion,
		PanelVersion: config.GetPanelVersion(), CreatedAt: time.Now().UnixMilli(),
		DBKind: kind, DBFile: dbFile, Certs: []bundleCert{},
	}
	type pending struct {
		zipPath string
		data    []byte
	}
	var files []pending
	for i, certPath := range s.referencedCertFiles() {
		entry := bundleCert{OriginalPath: certPath}
		data, err := os.ReadFile(certPath)
		if err != nil {
			entry.Missing = true
			logger.Warningf("Bundle export: referenced cert/key file %s unreadable, marked missing: %v", certPath, err)
		} else {
			sum := sha256.Sum256(data)
			entry.ZipPath = fmt.Sprintf("certs/%02d-%s", i, path.Base(filepath.ToSlash(certPath)))
			entry.SHA256 = hex.EncodeToString(sum[:])
			entry.Size = int64(len(data))
			files = append(files, pending{entry.ZipPath, data})
		}
		manifest.Certs = append(manifest.Certs, entry)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name string, data []byte) error {
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if err := write(dbFile, dbData); err != nil {
		return nil, "", err
	}
	for _, f := range files {
		if err := write(f.zipPath, f.data); err != nil {
			return nil, "", err
		}
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := write("manifest.json", raw); err != nil {
		return nil, "", err
	}
	if err := zw.Close(); err != nil {
		return nil, "", err
	}
	name := strings.TrimSuffix(s.BackupFilename(""), filepath.Ext(s.BackupFilename(""))) + "-bundle.zip"
	return buf.Bytes(), name, nil
}

type BundleImportResult struct {
	PanelVersion   string                     `json:"panelVersion"`
	CertsRestored  []string                   `json:"certsRestored"`
	CertsRelocated map[string]string          `json:"certsRelocated,omitempty"`
	CertsMissing   []string                   `json:"certsMissing,omitempty"`
	AddressRewrite *ReplaceAllAddressesResult `json:"addressRewrite,omitempty"`
	RestorePointID string                     `json:"restorePointId,omitempty"`
}

type BundleImportOptions struct {
	KeepHostSettings  bool
	RewriteAddress    string // explicit new address; wins over RewriteToPublicIP
	RewriteToPublicIP bool
}

// ImportBundle restores a migration bundle on this panel.
func (s *ServerService) ImportBundle(file multipart.File, opts BundleImportOptions) (*BundleImportResult, error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	return s.importBundleLocked(file, opts)
}

func (s *ServerService) importBundleLocked(file multipart.File, opts BundleImportOptions) (*BundleImportResult, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxBundleFileSize*2))
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, common.NewError("invalid bundle: not a zip file")
	}
	if len(zr.File) > maxBundleEntries {
		return nil, common.NewError("invalid bundle: too many entries")
	}
	entries := map[string]*zip.File{}
	for _, f := range zr.File {
		name := path.Clean(f.Name)
		if strings.HasPrefix(name, "../") || path.IsAbs(name) {
			return nil, common.NewErrorf("invalid bundle: unsafe entry path %q", f.Name)
		}
		entries[name] = f
	}
	readEntry := func(name string) ([]byte, error) {
		f, ok := entries[path.Clean(name)]
		if !ok {
			return nil, common.NewErrorf("invalid bundle: missing %s", name)
		}
		if f.UncompressedSize64 > maxBundleFileSize {
			return nil, common.NewErrorf("invalid bundle: %s is too large", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(io.LimitReader(rc, maxBundleFileSize+1))
	}

	manifestRaw, err := readEntry("manifest.json")
	if err != nil {
		return nil, err
	}
	var manifest bundleManifest
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, common.NewErrorf("invalid bundle manifest: %v", err)
	}
	if manifest.Format != bundleFormat || manifest.FormatVersion != bundleFormatVersion {
		return nil, common.NewErrorf("unsupported bundle format %q version %d", manifest.Format, manifest.FormatVersion)
	}
	dbData, err := readEntry(manifest.DBFile)
	if err != nil {
		return nil, err
	}
	// Read + verify every cert before touching the live database.
	certData := map[string][]byte{} // originalPath -> contents
	result := &BundleImportResult{PanelVersion: manifest.PanelVersion, CertsRestored: []string{}}
	for _, cert := range manifest.Certs {
		if cert.Missing || cert.ZipPath == "" {
			result.CertsMissing = append(result.CertsMissing, cert.OriginalPath)
			continue
		}
		data, err := readEntry(cert.ZipPath)
		if err != nil {
			return nil, err
		}
		if cert.SHA256 != "" {
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != cert.SHA256 {
				return nil, common.NewErrorf("invalid bundle: checksum mismatch for %s", cert.OriginalPath)
			}
		}
		certData[cert.OriginalPath] = data
	}

	// Resolve the rewrite target up front so a missing public IP fails
	// before the database is replaced, not after.
	rewriteAddr := strings.TrimSpace(opts.RewriteAddress)
	if rewriteAddr == "" && opts.RewriteToPublicIP {
		s.resolvePublicIPs()
		ipv4, ipv6 := s.publicIPs()
		rewriteAddr = ipv4
		if rewriteAddr == "" || rewriteAddr == "N/A" {
			rewriteAddr = ipv6
		}
		if rewriteAddr == "" || rewriteAddr == "N/A" {
			return nil, common.NewError("could not determine this server's public IP; pass the new address explicitly")
		}
	}

	pointsBefore, _ := listRestorePointsLocked()
	if err := s.importDBLocked(bytesFile{bytes.NewReader(dbData)}, importOptions{
		keepHostSettings: opts.KeepHostSettings,
		reason:           "pre-bundle-import",
	}); err != nil {
		return nil, err
	}
	if pointsAfter, err := listRestorePointsLocked(); err == nil && len(pointsAfter) > 0 {
		if len(pointsBefore) == 0 || pointsAfter[0].ID != pointsBefore[0].ID {
			result.RestorePointID = pointsAfter[0].ID
		}
	}

	// Put cert/key files back: original path first (settings then need no
	// change); if that is not writable here, park the file next to the DB
	// and rewrite every reference to the new location.
	relocated := map[string]string{}
	for originalPath, data := range certData {
		if err := writeCertFile(originalPath, data); err == nil {
			result.CertsRestored = append(result.CertsRestored, originalPath)
			continue
		}
		fallback := filepath.Join(filepath.Dir(config.GetDBPath()), "bundle-certs",
			filepath.Base(originalPath))
		if err := writeCertFile(fallback, data); err != nil {
			return result, common.NewErrorf("database imported, but cert/key file %s could not be written here or at %s: %v", originalPath, fallback, err)
		}
		relocated[originalPath] = fallback
		result.CertsRestored = append(result.CertsRestored, fallback)
	}
	if len(relocated) > 0 {
		result.CertsRelocated = relocated
		if err := rewriteCertReferences(relocated); err != nil {
			return result, common.NewErrorf("database imported and certs relocated, but rewriting cert references failed: %v", err)
		}
	}
	sort.Strings(result.CertsRestored)

	if rewriteAddr != "" {
		hostSvc := &HostService{}
		rewrite, err := hostSvc.ReplaceAllAddresses(rewriteAddr)
		if err != nil {
			return result, common.NewErrorf("database imported, but rewriting addresses to %s failed: %v", rewriteAddr, err)
		}
		result.AddressRewrite = rewrite
		if err := importRestartXray(s); err != nil {
			return result, common.NewErrorf("database imported and addresses rewritten to %s, but Xray failed to restart: %v", rewriteAddr, err)
		}
	}
	return result, nil
}

func writeCertFile(dst string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	// Keys and certs alike: owner-only is always safe for the panel user.
	return os.WriteFile(dst, data, 0o600)
}

// rewriteCertReferences points settings rows and inbound stream settings at
// relocated cert/key files.
func rewriteCertReferences(relocated map[string]string) error {
	db := database.GetDB()
	return db.Transaction(func(tx *gorm.DB) error {
		var settings []model.Setting
		if err := tx.Where("key IN ?", []string{"webCertFile", "webKeyFile", "subCertFile", "subKeyFile"}).Find(&settings).Error; err != nil {
			return err
		}
		for _, st := range settings {
			if next, ok := relocated[strings.TrimSpace(st.Value)]; ok {
				if err := tx.Model(&model.Setting{}).Where("id = ?", st.Id).Update("value", next).Error; err != nil {
					return err
				}
			}
		}
		var inbounds []model.Inbound
		if err := tx.Find(&inbounds).Error; err != nil {
			return err
		}
		for _, ib := range inbounds {
			next := ib.StreamSettings
			for old, newPath := range relocated {
				next = strings.ReplaceAll(next, old, newPath)
			}
			if next != ib.StreamSettings {
				if err := tx.Model(&model.Inbound{}).Where("id = ?", ib.Id).Update("stream_settings", next).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}
