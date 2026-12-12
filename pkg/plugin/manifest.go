// Package plugin hosts out-of-process plugins. Disk holds content only: the
// manifest, the executable and the UI bundle. The database holds the single
// piece of mutable state, the enable flag.
package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	// RootDir is the directory under the data directory that holds plugin
	// content. One directory per plugin, named by plugin id.
	RootDir = "plugins"

	// ManifestFilename must be at the archive root.
	ManifestFilename = "manifest.json"

	// RuntimeDir holds disposable sockets and captured output. It is removed
	// at every boot.
	RuntimeDir = ".runtime"

	maxManifestBytes = 64 << 10
)

var (
	// ErrNotFound means no plugin content or DB row exists for an id.
	ErrNotFound = errors.New("plugin not found")
	// ErrAlreadyExists means content already exists and overwrite was not
	// requested.
	ErrAlreadyExists = errors.New("plugin content already exists")
	// ErrNotRunning means the plugin process is not serving its socket.
	ErrNotRunning = errors.New("plugin is not running")

	// Postgres truncates identifiers to 63 bytes. The schema prefix "plugin_"
	// takes 7, so the id may use at most 56 bytes.
	idPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{1,55}$`)
)

// Manifest is the complete plugin declaration. It lives at the archive root
// and is re-read from disk; it is never authoritative in the database.
type Manifest struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Entrypoint string `json:"entrypoint"`
	UI         *UI    `json:"ui"`
}

// UI is the single left-bar contribution and the ES module that implements
// its content.
type UI struct {
	Entry      string  `json:"entry"`
	Label      string  `json:"label"`
	Icon       string  `json:"icon"`
	AdminEntry *string `json:"adminEntry,omitempty"`
}

// Validate is the manifest contract: identifiers, lengths, required sections,
// and relative paths. The plugin guide references this function instead of
// duplicating the field rules. It does not touch the filesystem.
func (m *Manifest) Validate() error {
	if m == nil {
		return errors.New("empty manifest")
	}
	if !idPattern.MatchString(m.ID) {
		return fmt.Errorf("invalid plugin id %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" || len(m.Name) > 128 {
		return errors.New("plugin name is required and must be at most 128 bytes")
	}
	if _, err := safeRelPath(m.Entrypoint); err != nil {
		return fmt.Errorf("invalid entrypoint: %w", err)
	}
	if m.UI == nil {
		return errors.New("ui is required")
	}
	if _, err := safeRelPath(m.UI.Entry); err != nil {
		return fmt.Errorf("invalid ui.entry: %w", err)
	}
	if m.UI.AdminEntry != nil {
		if _, err := safeRelPath(*m.UI.AdminEntry); err != nil {
			return fmt.Errorf("invalid ui.adminEntry: %w", err)
		}
	}
	if strings.TrimSpace(m.UI.Label) == "" || len(m.UI.Label) > 64 {
		return errors.New("ui.label is required and must be at most 64 bytes")
	}
	if strings.TrimSpace(m.UI.Icon) == "" || len(m.UI.Icon) > 128 {
		return errors.New("ui.icon is required and must be at most 128 bytes")
	}
	return nil
}

// ReadManifest reads and validates manifest.json without checking referenced
// files. Install uses it before applying the executable bit.
func ReadManifest(dir string) (*Manifest, error) {
	f, err := os.Open(filepath.Join(dir, ManifestFilename))
	if err != nil {
		return nil, fmt.Errorf("cannot open %s: %w", ManifestFilename, err)
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %w", ManifestFilename, err)
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("%s is too large", ManifestFilename)
	}

	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("cannot parse %s: %w", ManifestFilename, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// LoadManifest reads the manifest and verifies that the entrypoint and UI
// bundle exist.
func LoadManifest(dir string) (*Manifest, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return nil, err
	}

	entrypoint := filepath.Join(dir, filepath.FromSlash(m.Entrypoint))
	info, err := os.Stat(entrypoint)
	if err != nil {
		return nil, fmt.Errorf("entrypoint %q is missing: %w", m.Entrypoint, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("entrypoint %q is not a regular file", m.Entrypoint)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return nil, fmt.Errorf("entrypoint %q is not executable", m.Entrypoint)
	}

	ui := filepath.Join(dir, filepath.FromSlash(m.UI.Entry))
	uiInfo, err := os.Stat(ui)
	if err != nil {
		return nil, fmt.Errorf("ui.entry %q is missing: %w", m.UI.Entry, err)
	}
	if !uiInfo.Mode().IsRegular() {
		return nil, fmt.Errorf("ui.entry %q is not a regular file", m.UI.Entry)
	}

	return m, nil
}

func safeRelPath(p string) (string, error) {
	if p == "" {
		return "", errors.New("path is empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if path.IsAbs(p) {
		return "", errors.New("path must be relative")
	}
	cleaned := path.Clean(p)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", errors.New("path escapes the plugin directory")
	}
	return cleaned, nil
}

func safeJoin(root, name string) (string, error) {
	cleaned, err := safeRelPath(name)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, filepath.FromSlash(cleaned))
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the plugin directory")
	}
	return target, nil
}

func validID(id string) bool {
	return idPattern.MatchString(id)
}
