// Package backup keeps dated copies of the database, which also holds the
// configuration.
package backup

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"swbf2server/internal/store"
)

type Dir struct {
	Path  string
	Store *store.Store
	Keep  int
}

type File struct {
	File string `json:"file"`
	Size int64  `json:"size"`
	Time int64  `json:"time"`
}

var nameRE = regexp.MustCompile(`^swbf-\d{8}-\d{6}\.\d{3}\.db$`)

// Create writes a backup and deletes the oldest ones beyond Keep, except the
// one named by protect.
func (d *Dir) Create(protect string) (string, error) {
	name := "swbf-" + time.Now().UTC().Format("20060102-150405.000") + ".db"
	if err := d.Store.Backup(filepath.Join(d.Path, name)); err != nil {
		return "", err
	}
	list, err := d.List()
	if err != nil {
		return name, err
	}
	for _, f := range list[min(len(list), d.Keep):] {
		if f.File != protect {
			os.Remove(filepath.Join(d.Path, f.File))
		}
	}
	return name, nil
}

// List returns the backups, newest first.
func (d *Dir) List() ([]File, error) {
	entries, err := os.ReadDir(d.Path)
	if err != nil {
		return nil, err
	}
	out := []File{}
	for _, e := range entries {
		if i, err := e.Info(); err == nil && nameRE.MatchString(e.Name()) {
			out = append(out, File{e.Name(), i.Size(), i.ModTime().Unix()})
		}
	}
	slices.Reverse(out) // ReadDir sorts by name, which is by date
	return out, nil
}

// Find turns a backup's name into its path, refusing anything else.
func (d *Dir) Find(name string) (string, error) {
	p := filepath.Join(d.Path, name)
	if _, err := os.Stat(p); err != nil || !nameRE.MatchString(name) {
		return "", store.ErrNotFound
	}
	return p, nil
}

// Daily makes a backup whenever the newest one is a day old.
func (d *Dir) Daily(ctx context.Context) {
	for {
		list, err := d.List()
		if err == nil && (len(list) == 0 || time.Since(time.Unix(list[0].Time, 0)) > 24*time.Hour) {
			_, err = d.Create("")
		}
		if err != nil {
			log.Printf("daily backup failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}
