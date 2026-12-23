package application

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"masamong/internal/fsutil"
)

// What the instance takes on disk, how much room is left, and the attention items that say so before a
// backup or a write fails.

// dataDiskLow is the free space on the database's disk below which its writes may soon fail.
const dataDiskLow = 512 << 20

// diskUse is what the data folder holds beside the database.
type diskUse struct {
	backups map[string]kindUse // by kind; "" is a copy being made (or one left over by a crash)
	files   map[string]int64   // logs, images, imports, practice, other
}

type kindUse struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

// diskUse walks the data folder, for whoever asks to see it (the Maintenance page, `storage status`); the
// dashboard and the alerts only ask for the free space.
func (s *Service) diskUse() diskUse {
	key := "none"
	if fi, err := os.Stat(s.backupDir()); err == nil {
		key = fi.ModTime().String() // a backup came or went
	}
	use, _ := s.disk.get(key, func() (diskUse, bool, error) {
		use := diskUse{backups: map[string]kindUse{}, files: map[string]int64{}}
		db := s.Store.Path()
		entries, _ := os.ReadDir(s.DataRoot)
		for _, e := range entries {
			path := filepath.Join(s.DataRoot, e.Name())
			switch name := e.Name(); name {
			case "backups":
				copies, _ := os.ReadDir(path)
				for _, c := range copies {
					kind := ""
					if strings.HasPrefix(c.Name(), "backup-") {
						kind = backupKindOf(c.Name(), nil)
					}
					k := use.backups[kind]
					k.Count++
					k.Bytes += treeBytes(filepath.Join(path, c.Name()), "")
					use.backups[kind] = k
				}
			case "logs", "images", "practice":
				use.files[name] += treeBytes(path, db)
			case "imports", "rag_staging":
				use.files["imports"] += treeBytes(path, db)
			default:
				use.files["other"] += treeBytes(path, db)
			}
		}
		return use, true, nil
	})
	return use
}

// treeBytes is the size of a file or of every file in a folder, without the database db and the files beside it
// (they have a line of their own, wherever in the data folder they are). A link is not followed: what it points to
// lies somewhere else, and could be a whole disk.
func treeBytes(path, db string) (n int64) {
	_ = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if suffix, ok := strings.CutPrefix(p, db); ok && db != "" && slices.Contains([]string{"", "-wal", "-shm", "-journal"}, suffix) {
			return nil
		}
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil // a file that went away meanwhile takes no space
	})
	return n
}

// diskStatus is storage.status's "disk": the database file, the backups by kind, the other files, and the
// room left on the disk (on both disks when the backups have their own).
func (s *Service) diskStatus(ctx context.Context) map[string]any {
	use := s.diskUse()
	all := kindUse{}
	for _, k := range use.backups {
		all.Count += k.Count
		all.Bytes += k.Bytes
	}
	out := map[string]any{"backups": map[string]any{"count": all.Count, "bytes": all.Bytes, "kinds": use.backups}, "files": use.files}
	if s.Store.IsSQLite() {
		for name, suffix := range map[string]string{"database_bytes": "", "wal_bytes": "-wal"} {
			if fi, err := os.Stat(s.Store.Path() + suffix); err == nil {
				out[name] = fi.Size()
			}
		}
		// what deleted rows left behind: the file keeps it and new rows use it first
		var pages, size int64
		if s.Store.Reader().QueryRowContext(ctx, `SELECT freelist_count, page_size FROM pragma_freelist_count, pragma_page_size`).Scan(&pages, &size) == nil {
			out["reusable_bytes"] = pages * size
		}
	}
	if here, err := s.free(s.DataRoot); err == nil {
		out["free_bytes"] = here
	}
	if free, need, ok := s.backupRoom(ctx); ok {
		out["next_backup_bytes"] = need
		if s.backupsApart() {
			out["backup_free_bytes"] = free
		}
	}
	return out
}

// backupsApart reports whether the backups have a disk of their own.
func (s *Service) backupsApart() bool {
	return s.twoDisks || s.freeBytes == nil && !fsutil.SameDisk(s.DataRoot, s.backupDir())
}

// free is the space left on the disk that holds path.
func (s *Service) free(path string) (uint64, error) {
	if s.freeBytes != nil {
		return s.freeBytes(path)
	}
	return fsutil.FreeBytes(path)
}

// backupRoom is what the backups' disk has free and what the next backup needs; ok is false when either
// is unknown.
func (s *Service) backupRoom(ctx context.Context) (free, need uint64, ok bool) {
	need = s.backupNeed(ctx)
	dir := s.backupDir()
	if _, err := os.Stat(dir); err != nil {
		dir = s.DataRoot // the first backup makes it
	}
	free, err := s.free(dir)
	return free, need, err == nil
}

// diskAttention warns before the disk is full: the database's own first, then the room for the next backup
// (not while one is made: its copy takes the room now, and an old one goes when it is done).
func (s *Service) diskAttention() []attention {
	if s.practice || !s.Store.IsSQLite() {
		return nil
	}
	var out []attention
	if free, err := s.free(s.DataRoot); err == nil && free < dataDiskLow {
		out = append(out, attention{"danger", "disk_low", map[string]any{"free": sizeText(free)}, "/maintenance"})
		if !s.backupsApart() {
			return out // one full disk is one problem
		}
	}
	if free, need, ok := s.backupRoom(context.Background()); ok && free < need && s.backupNow.Load() == nil {
		out = append(out, attention{"warn", "backup_no_room", map[string]any{"free": sizeText(free), "need": sizeText(need)}, "/maintenance"})
	}
	return out
}

// sizeText is a size as the console writes it ("2.3 GB").
func sizeText(n uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if v < 10 && u > 0 {
		return fmt.Sprintf("%.1f %s", v, units[u])
	}
	return fmt.Sprintf("%.0f %s", v, units[u])
}
