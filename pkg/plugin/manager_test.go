package plugin

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type memoryStore struct {
	mu      sync.Mutex
	records map[string]Record
}

func newMemoryStore() *memoryStore {
	return &memoryStore{records: make(map[string]Record)}
}

func (s *memoryStore) List(context.Context) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.records))
	for _, r := range s.records {
		out = append(out, r)
	}
	return out, nil
}

func (s *memoryStore) SetEnabled(_ context.Context, id string, enabled bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[id] = Record{ID: id, Enabled: enabled}
	return nil
}

func (s *memoryStore) Delete(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.records, id)
	return nil
}

func (s *memoryStore) UpsertDisabled(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.records[id]; !ok {
		s.records[id] = Record{ID: id, Enabled: false}
	}
	return nil
}

func TestManifestAndArchiveValidation(t *testing.T) {
	dir := t.TempDir()
	m := &Manifest{
		ID:         "test_plugin",
		Name:       "Test",
		Entrypoint: "bin/plugin",
		UI:         &UI{Entry: "ui/index.js", Label: "Test", Icon: "mdi:test"},
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	m.UI.Entry = "../escape.js"
	if err := m.Validate(); err == nil {
		t.Fatal("path traversal in ui.entry accepted")
	}

	// Parent traversal must be rejected before anything is written.
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte("owned")
	if err := tw.WriteHeader(&tar.Header{Name: "../owned", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ExtractArchive(dir, &buf); err == nil {
		t.Fatal("tar traversal accepted")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "owned")); err == nil {
		t.Fatal("tar traversal wrote outside destination")
	}
}

func TestInstallEnableProxyUninstall(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain is required")
	}

	helper := buildHelperPlugin(t)
	store := newMemoryStore()
	root := t.TempDir()
	m := NewManager(Options{
		Root:         root,
		Store:        store,
		IdentityKey:  []byte("test-secret"),
		StartTimeout: 5 * time.Second,
		StopTimeout:  2 * time.Second,
	})
	ctx := context.Background()

	archive := makeArchive(t, helper)
	state, err := m.Install(ctx, bytes.NewReader(archive), InstallOptions{})
	if err != nil {
		t.Fatalf("install failed: %v", err)
	}
	if state.Enabled || state.Running {
		t.Fatalf("upload should land disabled, got %+v", state)
	}

	if err := m.SetEnabled(ctx, "test_plugin", true); err != nil {
		logBody, _ := os.ReadFile(filepath.Join(root, ".runtime", "test_plugin.log"))
		t.Fatalf("enable failed: %v log=%s", err, logBody)
	}
	state, _ = m.Get("test_plugin")
	if !state.Enabled || !state.Running {
		t.Fatalf("plugin not running after enable: %+v", state)
	}

	secret := m.pluginSecret("test_plugin")
	if !m.VerifySecret("test_plugin", secret) {
		t.Fatal("valid plugin secret rejected")
	}
	if m.VerifySecret("test_plugin", "wrong") {
		t.Fatal("invalid plugin secret accepted")
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://core/log", nil)
	req.URL.Path = "/log"
	m.Proxy("test_plugin", map[string]any{"sub": 1}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "hello-from-plugin") {
		t.Fatalf("unexpected proxy body: %s", rec.Body.String())
	}

	if err := m.SetEnabled(ctx, "test_plugin", false); err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if m.VerifySecret("test_plugin", secret) {
		t.Fatal("disabled plugin secret accepted")
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "http://core/log", nil)
	req.URL.Path = "/log"
	m.Proxy("test_plugin", nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("disabled proxy status = %d", rec.Code)
	}

	if err := m.SetEnabled(ctx, "test_plugin", true); err != nil {
		t.Fatalf("re-enable failed: %v", err)
	}
	if err := m.Uninstall(ctx, "test_plugin"); err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "test_plugin")); !os.IsNotExist(err) {
		t.Fatalf("content still exists after uninstall: %v", err)
	}
	store.mu.Lock()
	_, exists := store.records["test_plugin"]
	store.mu.Unlock()
	if exists {
		t.Fatal("database record still exists after uninstall")
	}
	m.Shutdown(ctx)
}

func buildHelperPlugin(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := `package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	f := os.NewFile(3, "plugin-socket")
	ln, err := net.FileListener(f)
	if err != nil { panic(err) }
	f.Close()
	http.HandleFunc("/log", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, ` + "`" + `{"lines":["hello-from-plugin"]}` + "`" + `)
	})
	http.Serve(ln, nil)
}
`
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module helper\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "plugin")
	cmd := exec.Command("go", "build", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to build helper plugin: %v\n%s", err, b)
	}
	return out
}

func makeArchive(t *testing.T, helper string) []byte {
	t.Helper()
	manifest := Manifest{
		ID:         "test_plugin",
		Name:       "Test plugin",
		Entrypoint: "bin/plugin",
		UI:         &UI{Entry: "ui/index.js", Label: "Test", Icon: "mdi:test"},
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(helper)
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, mode int64, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	add(ManifestFilename, 0o644, raw)
	add("bin/plugin", 0o755, binary)
	add("ui/index.js", 0o644, []byte("export default function(){ return null }\n"))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
