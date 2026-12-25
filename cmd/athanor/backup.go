package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	backupManifestName    = "manifest.json"
	backupBrainName       = "brain.db"
	backupVaultName       = "vault.db"
	backupManifestVersion = 1
	maxManifestBytes      = 1 << 20 // 1 MiB
)

type backupManifest struct {
	Version   int            `json:"version"`
	CreatedAt time.Time      `json:"created_at"`
	Files     []manifestFile `json:"files"`
}

type manifestFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupOptions struct {
	DBPath    string
	OutPath   string
	VaultPath string
	Keep      int
}

type restoreOptions struct {
	InPath    string
	DBPath    string
	VaultPath string
	Force     bool
}

func runBackupCLI(args []string) error {
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	var opts backupOptions
	fs.StringVar(&opts.DBPath, "db", envOr("ATHANOR_DB", defaultDB()), "SQLite brain path to hot-snapshot")
	fs.StringVar(&opts.OutPath, "out", "", "output .tar.gz backup archive path (required)")
	fs.StringVar(&opts.VaultPath, "vault", envOr("ATHANOR_VAULT", ""), "optional vault.db path (defaults to vault.db beside -db if present)")
	fs.IntVar(&opts.Keep, "keep", 0, "keep only the newest N .tar.gz backups in the output directory (0 keeps all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := runBackup(context.Background(), opts); err != nil {
		return err
	}
	log.Printf("athanor backup: wrote %s", opts.OutPath)
	return nil
}

func runRestoreCLI(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	var opts restoreOptions
	fs.StringVar(&opts.InPath, "in", "", "input .tar.gz backup archive path (required)")
	fs.StringVar(&opts.DBPath, "db", envOr("ATHANOR_DB", defaultDB()), "destination SQLite brain path")
	fs.StringVar(&opts.VaultPath, "vault", envOr("ATHANOR_VAULT", ""), "optional destination vault.db path (defaults to vault.db beside -db)")
	fs.BoolVar(&opts.Force, "force", false, "overwrite existing database files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := runRestore(opts); err != nil {
		return err
	}
	log.Printf("athanor restore: restored %s from %s", opts.DBPath, opts.InPath)
	return nil
}

func runBackup(ctx context.Context, opts backupOptions) error {
	opts.DBPath = strings.TrimSpace(opts.DBPath)
	opts.OutPath = strings.TrimSpace(opts.OutPath)
	opts.VaultPath = strings.TrimSpace(opts.VaultPath)

	if opts.DBPath == "" {
		return errors.New("backup: -db is required")
	}
	if isDSN(opts.DBPath) {
		return errors.New("backup: -db is a PostgreSQL DSN; use pg_dump for PostgreSQL brains")
	}
	if opts.OutPath == "" {
		return errors.New("backup: -out is required")
	}
	if opts.Keep < 0 {
		return errors.New("backup: -keep cannot be negative")
	}
	if err := requireRegularFile(opts.DBPath); err != nil {
		return fmt.Errorf("backup: brain %s: %w", opts.DBPath, err)
	}

	vaultSrc := opts.VaultPath
	if vaultSrc != "" {
		if err := requireRegularFile(vaultSrc); err != nil {
			return fmt.Errorf("backup: vault %s: %w", vaultSrc, err)
		}
	} else {
		candidate := filepath.Join(filepath.Dir(opts.DBPath), backupVaultName)
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			vaultSrc = candidate
		}
	}

	outDir := filepath.Dir(opts.OutPath)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return fmt.Errorf("backup: create output dir: %w", err)
	}

	stageDir, err := os.MkdirTemp("", "athanor-backup-*")
	if err != nil {
		return fmt.Errorf("backup: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return fmt.Errorf("backup: chmod temp dir: %w", err)
	}

	type stagedFile struct {
		archiveName string
		diskPath    string
		meta        manifestFile
	}
	var files []stagedFile

	brainSnap := filepath.Join(stageDir, backupBrainName)
	if err := sqliteVacuumInto(ctx, opts.DBPath, brainSnap); err != nil {
		return fmt.Errorf("backup: snapshot brain: %w", err)
	}
	brainMeta, err := hashFile(brainSnap, backupBrainName)
	if err != nil {
		return fmt.Errorf("backup: hash brain snapshot: %w", err)
	}
	files = append(files, stagedFile{archiveName: backupBrainName, diskPath: brainSnap, meta: brainMeta})

	if vaultSrc != "" {
		vaultSnap := filepath.Join(stageDir, backupVaultName)
		if err := sqliteVacuumInto(ctx, vaultSrc, vaultSnap); err != nil {
			return fmt.Errorf("backup: snapshot vault: %w", err)
		}
		vaultMeta, err := hashFile(vaultSnap, backupVaultName)
		if err != nil {
			return fmt.Errorf("backup: hash vault snapshot: %w", err)
		}
		files = append(files, stagedFile{archiveName: backupVaultName, diskPath: vaultSnap, meta: vaultMeta})
	}

	manifest := backupManifest{
		Version:   backupManifestVersion,
		CreatedAt: time.Now().UTC(),
		Files:     make([]manifestFile, 0, len(files)),
	}
	for _, f := range files {
		manifest.Files = append(manifest.Files, f.meta)
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("backup: marshal manifest: %w", err)
	}

	tmpPath := opts.OutPath + ".tmp"
	if err := writeBackupArchive(tmpPath, manifestBytes, func(tw *tar.Writer) error {
		for _, f := range files {
			if err := addFileToTar(tw, f.diskPath, f.archiveName, f.meta.Size); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("backup: write archive: %w", err)
	}
	if err := os.Rename(tmpPath, opts.OutPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("backup: commit archive: %w", err)
	}
	if err := os.Chmod(opts.OutPath, 0o600); err != nil {
		return fmt.Errorf("backup: chmod archive: %w", err)
	}

	if opts.Keep > 0 {
		if err := pruneOldBackups(outDir, filepath.Base(opts.OutPath), opts.Keep); err != nil {
			return fmt.Errorf("backup: prune old backups: %w", err)
		}
	}
	return nil
}

func sqliteVacuumInto(ctx context.Context, srcPath, dstPath string) error {
	db, err := sql.Open("sqlite", srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		return fmt.Errorf("busy_timeout: %w", err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dstPath); err != nil {
		return fmt.Errorf("VACUUM INTO: %w", err)
	}
	if err := os.Chmod(dstPath, 0o600); err != nil {
		return err
	}
	return nil
}

func writeBackupArchive(tmpPath string, manifestBytes []byte, writeEntries func(tw *tar.Writer) error) (retErr error) {
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			_ = f.Close()
		}
	}()

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	now := time.Now().UTC()

	if err := tw.WriteHeader(&tar.Header{
		Name:     backupManifestName,
		Mode:     0o600,
		Size:     int64(len(manifestBytes)),
		ModTime:  now,
		Typeflag: tar.TypeReg,
	}); err != nil {
		return err
	}
	if _, err := tw.Write(manifestBytes); err != nil {
		return err
	}
	if err := writeEntries(tw); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	return f.Close()
}

func addFileToTar(tw *tar.Writer, diskPath, archiveName string, size int64) error {
	in, err := os.Open(diskPath)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	hdr := &tar.Header{
		Name:     archiveName,
		Mode:     0o600,
		Size:     size,
		ModTime:  time.Now().UTC(),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if _, err := io.Copy(tw, in); err != nil {
		return err
	}
	return nil
}

func hashFile(path, archiveName string) (manifestFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return manifestFile{}, err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return manifestFile{}, err
	}
	return manifestFile{
		Name:   archiveName,
		Size:   n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

func pruneOldBackups(dir, keepName string, keep int) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	type candidate struct {
		name    string
		modTime time.Time
	}
	var backups []candidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tmp") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		backups = append(backups, candidate{name: name, modTime: info.ModTime()})
	}
	if len(backups) <= keep {
		return nil
	}
	sort.Slice(backups, func(i, j int) bool {
		if !backups[i].modTime.Equal(backups[j].modTime) {
			return backups[i].modTime.After(backups[j].modTime)
		}
		return backups[i].name > backups[j].name
	})

	kept := 0
	for _, b := range backups {
		if b.name == keepName {
			kept++
			continue
		}
		if kept < keep {
			kept++
			continue
		}
		if err := os.Remove(filepath.Join(dir, b.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func runRestore(opts restoreOptions) error {
	opts.InPath = strings.TrimSpace(opts.InPath)
	opts.DBPath = strings.TrimSpace(opts.DBPath)
	opts.VaultPath = strings.TrimSpace(opts.VaultPath)

	if opts.InPath == "" {
		return errors.New("restore: -in is required")
	}
	if opts.DBPath == "" {
		return errors.New("restore: -db is required")
	}
	if isDSN(opts.DBPath) {
		return errors.New("restore: -db is a PostgreSQL DSN; use pg_restore for PostgreSQL brains")
	}
	if err := requireRegularFile(opts.InPath); err != nil {
		return fmt.Errorf("restore: archive %s: %w", opts.InPath, err)
	}
	if !opts.Force && pathExists(opts.DBPath) {
		return fmt.Errorf("restore: destination %s already exists (pass -force to overwrite)", opts.DBPath)
	}

	// Validate every entry in the archive before touching any destination file.
	stageDir, err := os.MkdirTemp("", "athanor-restore-*")
	if err != nil {
		return fmt.Errorf("restore: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(stageDir) }()
	if err := os.Chmod(stageDir, 0o700); err != nil {
		return fmt.Errorf("restore: chmod temp dir: %w", err)
	}

	extracted, manifest, err := validateAndExtractArchive(opts.InPath, stageDir)
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	brainStage, hasBrain := extracted[backupBrainName]
	if !hasBrain {
		return errors.New("restore: archive does not contain brain.db")
	}
	if manifest != nil {
		for _, expected := range manifest.Files {
			staged, ok := extracted[expected.Name]
			if !ok {
				return fmt.Errorf("restore: archive missing file %q declared in manifest", expected.Name)
			}
			actual, err := hashFile(staged, expected.Name)
			if err != nil {
				return fmt.Errorf("restore: verify %s: %w", expected.Name, err)
			}
			if actual.Size != expected.Size || actual.SHA256 != expected.SHA256 {
				return fmt.Errorf("restore: checksum mismatch for %s", expected.Name)
			}
		}
	}

	vaultStage, hasVault := extracted[backupVaultName]
	vaultDst := opts.VaultPath
	if hasVault && vaultDst == "" {
		vaultDst = filepath.Join(filepath.Dir(opts.DBPath), backupVaultName)
	}
	if hasVault && !opts.Force && pathExists(vaultDst) {
		return fmt.Errorf("restore: destination vault %s already exists (pass -force to overwrite)", vaultDst)
	}

	if err := installRestoredFile(brainStage, opts.DBPath); err != nil {
		return fmt.Errorf("restore: write brain %s: %w", opts.DBPath, err)
	}
	if hasVault {
		if err := installRestoredFile(vaultStage, vaultDst); err != nil {
			return fmt.Errorf("restore: write vault %s: %w", vaultDst, err)
		}
	}
	return nil
}

func validateAndExtractArchive(archivePath, stageDir string) (map[string]string, *backupManifest, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid gzip stream: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	extracted := map[string]string{}
	var manifest *backupManifest

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read tar entry: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			return nil, nil, fmt.Errorf("rejecting non-regular archive entry %q (type %d)", hdr.Name, hdr.Typeflag)
		}
		cleanName, err := validateArchiveEntryName(hdr.Name)
		if err != nil {
			return nil, nil, err
		}
		if _, dup := extracted[cleanName]; dup {
			return nil, nil, fmt.Errorf("duplicate archive entry %q", cleanName)
		}

		if cleanName == backupManifestName {
			if hdr.Size > maxManifestBytes {
				return nil, nil, fmt.Errorf("manifest.json exceeds %d bytes", maxManifestBytes)
			}
			raw, err := io.ReadAll(io.LimitReader(tr, maxManifestBytes+1))
			if err != nil {
				return nil, nil, fmt.Errorf("read manifest.json: %w", err)
			}
			if len(raw) > maxManifestBytes {
				return nil, nil, fmt.Errorf("manifest.json exceeds %d bytes", maxManifestBytes)
			}
			var m backupManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, nil, fmt.Errorf("invalid manifest.json: %w", err)
			}
			manifest = &m
			extracted[cleanName] = ""
			continue
		}

		dst := filepath.Join(stageDir, cleanName)
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
		if err != nil {
			return nil, nil, err
		}
		if _, err := io.Copy(out, tr); err != nil {
			_ = out.Close()
			return nil, nil, err
		}
		if err := out.Close(); err != nil {
			return nil, nil, err
		}
		extracted[cleanName] = dst
	}
	return extracted, manifest, nil
}

// validateArchiveEntryName rejects absolute paths, path traversal (`..`),
// backslashes, nested directories, and unexpected filenames.
func validateArchiveEntryName(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("rejecting empty archive entry name")
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "\\") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("rejecting absolute archive path %q", raw)
	}
	if strings.Contains(raw, "\\") {
		return "", fmt.Errorf("rejecting backslash in archive path %q", raw)
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", fmt.Errorf("rejecting path traversal in archive entry %q", raw)
		}
	}
	if strings.Contains(raw, "/") {
		return "", fmt.Errorf("rejecting nested archive path %q", raw)
	}
	switch raw {
	case backupManifestName, backupBrainName, backupVaultName:
		return raw, nil
	default:
		return "", fmt.Errorf("rejecting unexpected archive entry %q", raw)
	}
}

func installRestoredFile(stagePath, dstPath string) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return err
	}
	tmpPath := dstPath + ".restore.tmp"
	in, err := os.Open(stagePath)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(dstPath, 0o600); err != nil {
		return err
	}
	// Remove stale SQLite WAL/SHM sidecars so SQLite does not replay old frames
	// onto the restored database.
	_ = os.Remove(dstPath + "-wal")
	_ = os.Remove(dstPath + "-shm")
	return nil
}

func requireRegularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	return nil
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
