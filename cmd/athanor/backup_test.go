package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func createTestSQLiteDB(t *testing.T, path, table, value string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite %s: %v", path, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`PRAGMA journal_mode = WAL`); err != nil {
		t.Fatalf("wal mode: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE ` + table + ` (id INTEGER PRIMARY KEY, val TEXT NOT NULL)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO `+table+` (val) VALUES (?)`, value); err != nil {
		t.Fatalf("insert: %v", err)
	}
	return db
}

func readTestSQLiteVal(t *testing.T, path, table string) string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open restored sqlite %s: %v", path, err)
	}
	defer func() { _ = db.Close() }()

	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q, want ok", integrity)
	}
	var val string
	if err := db.QueryRow(`SELECT val FROM ` + table + ` LIMIT 1`).Scan(&val); err != nil {
		t.Fatalf("select: %v", err)
	}
	return val
}

func TestBackupAndRestoreOnlineWithVault(t *testing.T) {
	dir := t.TempDir()
	brainPath := filepath.Join(dir, "brain.db")
	vaultPath := filepath.Join(dir, "vault.db")
	backupPath := filepath.Join(dir, "backups", "snap-01.tar.gz")

	// Keep both SQLite databases open in WAL mode while backing up to prove
	// VACUUM INTO hot-snapshots live databases safely.
	_ = createTestSQLiteDB(t, brainPath, "facts", "athanor-live-brain")
	_ = createTestSQLiteDB(t, vaultPath, "tokens", "athanor-live-vault")

	if err := runBackup(context.Background(), backupOptions{
		DBPath:  brainPath,
		OutPath: backupPath,
	}); err != nil {
		t.Fatalf("runBackup: %v", err)
	}

	// Verify archive file permissions are 0600.
	info, err := os.Stat(backupPath)
	if err != nil {
		t.Fatalf("stat backup: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("backup archive perm = %04o, want 0600", perm)
	}
	// Verify no .tmp artifact was left behind.
	if pathExists(backupPath + ".tmp") {
		t.Fatalf("leftover .tmp file found")
	}

	// Inspect manifest inside the archive.
	manifest := readManifestFromArchive(t, backupPath)
	if manifest.Version != backupManifestVersion || len(manifest.Files) != 2 {
		t.Fatalf("manifest = %+v, want version %d and 2 files", manifest, backupManifestVersion)
	}

	// Restore into a fresh directory.
	restoreDir := filepath.Join(dir, "restored")
	restoredBrain := filepath.Join(restoreDir, "brain.db")
	restoredVault := filepath.Join(restoreDir, "vault.db")

	if err := runRestore(restoreOptions{
		InPath: backupPath,
		DBPath: restoredBrain,
	}); err != nil {
		t.Fatalf("runRestore: %v", err)
	}

	for _, p := range []string{restoredBrain, restoredVault} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat restored %s: %v", p, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("restored %s perm = %04o, want 0600", p, perm)
		}
	}

	if got := readTestSQLiteVal(t, restoredBrain, "facts"); got != "athanor-live-brain" {
		t.Fatalf("restored brain value = %q, want athanor-live-brain", got)
	}
	if got := readTestSQLiteVal(t, restoredVault, "tokens"); got != "athanor-live-vault" {
		t.Fatalf("restored vault value = %q, want athanor-live-vault", got)
	}

	// Refuses to overwrite existing DB without -force.
	if err := runRestore(restoreOptions{
		InPath: backupPath,
		DBPath: restoredBrain,
		Force:  false,
	}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("restore without -force = %v, want already exists error", err)
	}

	// Succeeds with -force and removes stale WAL/SHM sidecars.
	staleWAL := restoredBrain + "-wal"
	if err := os.WriteFile(staleWAL, []byte("stale-wal"), 0o600); err != nil {
		t.Fatalf("write stale wal: %v", err)
	}
	if err := runRestore(restoreOptions{
		InPath: backupPath,
		DBPath: restoredBrain,
		Force:  true,
	}); err != nil {
		t.Fatalf("restore with -force: %v", err)
	}
	if pathExists(staleWAL) {
		t.Fatalf("stale WAL sidecar was not removed on force restore")
	}
}

func TestBackupKeepPrunesOldArchives(t *testing.T) {
	dir := t.TempDir()
	brainPath := filepath.Join(dir, "brain.db")
	_ = createTestSQLiteDB(t, brainPath, "facts", "keep-test")

	outDir := filepath.Join(dir, "backups")
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// Seed 3 older backup files with staggered modtimes.
	base := time.Now().Add(-10 * time.Minute)
	oldNames := []string{"old-1.tar.gz", "old-2.tar.gz", "old-3.tar.gz"}
	for i, name := range oldNames {
		p := filepath.Join(outDir, name)
		if err := os.WriteFile(p, []byte("dummy"), 0o600); err != nil {
			t.Fatalf("seed %s: %v", name, err)
		}
		ts := base.Add(time.Duration(i) * time.Minute)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}

	newest := filepath.Join(outDir, "new-4.tar.gz")
	if err := runBackup(context.Background(), backupOptions{
		DBPath:  brainPath,
		OutPath: newest,
		Keep:    2,
	}); err != nil {
		t.Fatalf("runBackup keep=2: %v", err)
	}

	if pathExists(filepath.Join(outDir, "old-1.tar.gz")) || pathExists(filepath.Join(outDir, "old-2.tar.gz")) {
		t.Fatalf("expected old-1.tar.gz and old-2.tar.gz to be pruned")
	}
	if !pathExists(filepath.Join(outDir, "old-3.tar.gz")) || !pathExists(newest) {
		t.Fatalf("expected old-3.tar.gz and new-4.tar.gz to be kept")
	}
}

func TestRestoreRejectsMaliciousArchives(t *testing.T) {
	cases := []struct {
		name  string
		write func(tw *tar.Writer) error
	}{
		{
			name: "parent traversal",
			write: func(tw *tar.Writer) error {
				if err := tw.WriteHeader(&tar.Header{Name: "../escape.db", Mode: 0o600, Size: 4, Typeflag: tar.TypeReg}); err != nil {
					return err
				}
				_, err := tw.Write([]byte("evil"))
				return err
			},
		},
		{
			name: "absolute path",
			write: func(tw *tar.Writer) error {
				if err := tw.WriteHeader(&tar.Header{Name: "/tmp/brain.db", Mode: 0o600, Size: 4, Typeflag: tar.TypeReg}); err != nil {
					return err
				}
				_, err := tw.Write([]byte("evil"))
				return err
			},
		},
		{
			name: "symlink entry",
			write: func(tw *tar.Writer) error {
				return tw.WriteHeader(&tar.Header{Name: "brain.db", Linkname: "/etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink})
			},
		},
		{
			name: "non-regular directory",
			write: func(tw *tar.Writer) error {
				return tw.WriteHeader(&tar.Header{Name: "subdir", Mode: 0o755, Typeflag: tar.TypeDir})
			},
		},
		{
			name: "unexpected filename",
			write: func(tw *tar.Writer) error {
				if err := tw.WriteHeader(&tar.Header{Name: "other.txt", Mode: 0o600, Size: 2, Typeflag: tar.TypeReg}); err != nil {
					return err
				}
				_, err := tw.Write([]byte("hi"))
				return err
			},
		},
		{
			name: "checksum mismatch",
			write: func(tw *tar.Writer) error {
				m := backupManifest{
					Version: 1,
					Files:   []manifestFile{{Name: "brain.db", Size: 4, SHA256: strings.Repeat("0", 64)}},
				}
				mb, _ := json.Marshal(m)
				if err := tw.WriteHeader(&tar.Header{Name: "manifest.json", Mode: 0o600, Size: int64(len(mb)), Typeflag: tar.TypeReg}); err != nil {
					return err
				}
				if _, err := tw.Write(mb); err != nil {
					return err
				}
				if err := tw.WriteHeader(&tar.Header{Name: "brain.db", Mode: 0o600, Size: 4, Typeflag: tar.TypeReg}); err != nil {
					return err
				}
				_, err := tw.Write([]byte("data"))
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			archive := filepath.Join(dir, "bad.tar.gz")
			f, err := os.Create(archive)
			if err != nil {
				t.Fatalf("create archive: %v", err)
			}
			gz := gzip.NewWriter(f)
			tw := tar.NewWriter(gz)
			if err := tc.write(tw); err != nil {
				t.Fatalf("write tar: %v", err)
			}
			_ = tw.Close()
			_ = gz.Close()
			_ = f.Close()

			dst := filepath.Join(dir, "out", "brain.db")
			if err := runRestore(restoreOptions{InPath: archive, DBPath: dst}); err == nil {
				t.Fatalf("expected restore to reject %s archive, got nil", tc.name)
			}
			if pathExists(dst) {
				t.Fatalf("destination %s was created despite rejected archive", dst)
			}
		})
	}
}

func TestBackupRestoreRejectPostgresDSN(t *testing.T) {
	if err := runBackup(context.Background(), backupOptions{
		DBPath:  "postgres://user:pass@localhost:5432/athanor",
		OutPath: filepath.Join(t.TempDir(), "out.tar.gz"),
	}); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("backup DSN error = %v, want PostgreSQL refusal", err)
	}
	if err := runRestore(restoreOptions{
		InPath: filepath.Join(t.TempDir(), "in.tar.gz"),
		DBPath: "postgresql://user:pass@localhost:5432/athanor",
	}); err == nil || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Fatalf("restore DSN error = %v, want PostgreSQL refusal", err)
	}
}

func readManifestFromArchive(t *testing.T, archivePath string) backupManifest {
	t.Helper()
	f, err := os.Open(archivePath)
	if err != nil {
		t.Fatalf("open archive: %v", err)
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip: %v", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Name == backupManifestName {
			raw, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("read manifest: %v", err)
			}
			var m backupManifest
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatalf("unmarshal manifest: %v", err)
			}
			return m
		}
	}
	t.Fatalf("manifest.json not found in %s", archivePath)
	return backupManifest{}
}
