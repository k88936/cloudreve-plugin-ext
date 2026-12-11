package plugin

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
)

const (
	DefaultStartTimeout = 10 * time.Second
	DefaultStopTimeout  = 5 * time.Second
)

// Record is the persisted state of a plugin: only its enable flag.
type Record struct {
	ID      string
	Enabled bool
}

// Store reads and writes the plugin enable flag. It is the only persistence
// the plugin host uses.
type Store interface {
	List(ctx context.Context) ([]Record, error)
	// SetEnabled upserts the record for id.
	SetEnabled(ctx context.Context, id string, enabled bool) error
	Delete(ctx context.Context, id string) error
	// UpsertDisabled registers a plugin discovered on disk without turning it
	// on.
	UpsertDisabled(ctx context.Context, id string) error
}

// PluginState is the per-boot snapshot of a plugin. Only Enabled comes from
// the database. Manifest comes from disk. Running and Err are derived.
type PluginState struct {
	ID       string    `json:"id"`
	Enabled  bool      `json:"enabled"`
	Manifest *Manifest `json:"manifest,omitempty"`
	Running  bool      `json:"running"`
	Err      string    `json:"error,omitempty"`

	mu       sync.RWMutex
	dir      string
	socket   string
	cmd      *exec.Cmd
	done     chan struct{}
	exitErr  error
	proxy    *httputil.ReverseProxy
	logFile  *os.File
	relay    Relay
	stopping bool
}

// Discovery is one left-bar entry returned to the SPA.
type Discovery struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	Path  string `json:"path"`
	Entry string `json:"entry"`
}

// InstallOptions controls an upload.
type InstallOptions struct {
	Enable    bool
	Overwrite bool
}

// Options configures a Manager.
type Options struct {
	Logger       logging.Logger
	Root         string
	Store        Store
	IdentityKey  []byte
	CoreURL      string
	Database     Database
	StartTimeout time.Duration
	StopTimeout  time.Duration
}

// Manager owns the plugin directory and the processes derived from it.
type Manager struct {
	logger       logging.Logger
	root         string
	runtimeDir   string
	store        Store
	identityKey  []byte
	coreURL      string
	database     Database
	startTimeout time.Duration
	stopTimeout  time.Duration

	installMu sync.Mutex
	mu        sync.RWMutex
	plugins   map[string]*PluginState
	started   bool
}

// NewManager creates a plugin manager.
func NewManager(opts Options) *Manager {
	if opts.StartTimeout <= 0 {
		opts.StartTimeout = DefaultStartTimeout
	}
	if opts.StopTimeout <= 0 {
		opts.StopTimeout = DefaultStopTimeout
	}
	if opts.Logger == nil {
		opts.Logger = logging.NewConsoleLogger(logging.LevelError)
	}
	if abs, err := filepath.Abs(opts.Root); err == nil {
		opts.Root = abs
	}
	return &Manager{
		logger:       opts.Logger,
		root:         opts.Root,
		runtimeDir:   filepath.Join(opts.Root, RuntimeDir),
		store:        opts.Store,
		identityKey:  opts.IdentityKey,
		coreURL:      opts.CoreURL,
		database:     opts.Database,
		startTimeout: opts.StartTimeout,
		stopTimeout:  opts.StopTimeout,
		plugins:      make(map[string]*PluginState),
	}
}

// Start scans disk and the database, then starts enabled plugins. A single
// plugin failure is reported, never fatal to core. It does not run a restart
// loop: a failed plugin remains broken until SetEnabled or a later Start.
// Content without a DB row is registered disabled; a row without content is
// reported as missing.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.mu.Unlock()

	m.logger.Info("Plugin root: %s", m.root)
	if err := os.MkdirAll(m.root, 0o700); err != nil {
		m.logger.Error("Failed to create plugin root %q: %s", m.root, err)
		return
	}
	if err := os.RemoveAll(m.runtimeDir); err != nil {
		m.logger.Warning("Failed to clean plugin runtime directory %q: %s", m.runtimeDir, err)
	}
	if err := os.MkdirAll(m.runtimeDir, 0o700); err != nil {
		m.logger.Error("Failed to create plugin runtime directory %q: %s", m.runtimeDir, err)
		return
	}

	records := make(map[string]Record)
	if m.store != nil {
		list, err := m.store.List(ctx)
		if err != nil {
			m.logger.Error("Failed to read plugin state: %s", err)
		} else {
			for _, r := range list {
				records[r.ID] = r
			}
		}
	}

	entries, err := os.ReadDir(m.root)
	if err != nil {
		m.logger.Error("Failed to read plugin root %q: %s", m.root, err)
		return
	}

	seen := make(map[string]bool)
	var toStart []*PluginState
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dirName := entry.Name()
		dir := filepath.Join(m.root, dirName)
		record, hasRecord := records[dirName]

		manifest, loadErr := LoadManifest(dir)
		if loadErr != nil {
			st := &PluginState{
				ID:      dirName,
				Enabled: hasRecord && record.Enabled,
				Err:     loadErr.Error(),
				dir:     dir,
			}
			m.mu.Lock()
			m.plugins[dirName] = st
			m.mu.Unlock()
			seen[dirName] = true
			m.logger.Error("Plugin %q is declared but invalid: %s", dirName, loadErr)
			continue
		}
		if manifest.ID != dirName {
			st := &PluginState{
				ID:       dirName,
				Enabled:  hasRecord && record.Enabled,
				Manifest: manifest,
				Err:      fmt.Sprintf("manifest id %q does not match directory %q", manifest.ID, dirName),
				dir:      dir,
			}
			m.mu.Lock()
			m.plugins[dirName] = st
			m.mu.Unlock()
			seen[dirName] = true
			m.logger.Error("Plugin directory %q does not match manifest id %q.", dirName, manifest.ID)
			continue
		}

		enabled := hasRecord && record.Enabled
		if !hasRecord && m.store != nil {
			if err := m.store.UpsertDisabled(ctx, dirName); err != nil {
				m.logger.Error("Failed to register plugin %q: %s", dirName, err)
			}
		}

		st := &PluginState{
			ID:       dirName,
			Enabled:  enabled,
			Manifest: manifest,
			dir:      dir,
		}
		m.mu.Lock()
		m.plugins[dirName] = st
		m.mu.Unlock()
		seen[dirName] = true
		if enabled {
			toStart = append(toStart, st)
		}
	}

	for id, record := range records {
		if seen[id] {
			continue
		}
		st := &PluginState{
			ID:      id,
			Enabled: record.Enabled,
			Err:     fmt.Sprintf("content missing: %s", filepath.Join(m.root, id)),
			dir:     filepath.Join(m.root, id),
		}
		m.mu.Lock()
		m.plugins[id] = st
		m.mu.Unlock()
	}

	var wg sync.WaitGroup
	for _, st := range toStart {
		wg.Add(1)
		go func(st *PluginState) {
			defer wg.Done()
			if err := m.start(st); err != nil {
				m.logger.Error("Failed to start plugin %q: %s", st.ID, err)
			}
		}(st)
	}
	wg.Wait()
}

// Shutdown stops every plugin before core tears down the internals a plugin
// may still call.
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.RLock()
	states := make([]*PluginState, 0, len(m.plugins))
	for _, st := range m.plugins {
		states = append(states, st)
	}
	m.mu.RUnlock()

	var wg sync.WaitGroup
	for _, st := range states {
		wg.Add(1)
		go func(st *PluginState) {
			defer wg.Done()
			st.stop(m.stopTimeout)
		}(st)
	}
	wg.Wait()
}

// List returns every declared plugin, including broken and disabled ones.
func (m *Manager) List() []PluginState {
	m.mu.RLock()
	states := make([]*PluginState, 0, len(m.plugins))
	for _, st := range m.plugins {
		states = append(states, st)
	}
	m.mu.RUnlock()

	result := make([]PluginState, 0, len(states))
	for _, st := range states {
		result = append(result, st.snapshot())
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Get returns one plugin snapshot.
func (m *Manager) Get(id string) (PluginState, bool) {
	m.mu.RLock()
	st := m.plugins[id]
	m.mu.RUnlock()
	if st == nil {
		return PluginState{}, false
	}
	return st.snapshot(), true
}

// VerifySecret reports whether secret is the credential for an enabled plugin
// with valid content. The comparison is constant time.
func (m *Manager) VerifySecret(id, secret string) bool {
	if !validID(id) || secret == "" {
		return false
	}

	state, ok := m.Get(id)
	if !ok || !state.Enabled || state.Manifest == nil {
		return false
	}

	expected := m.pluginSecret(id)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(secret)) == 1
}

// Discovery returns enabled plugins that contribute a left-bar entry. It does
// not require the plugin process to be running; a broken plugin still appears
// and its data calls fail through the proxy.
func (m *Manager) Discovery() []Discovery {
	m.mu.RLock()
	states := make([]*PluginState, 0, len(m.plugins))
	for _, st := range m.plugins {
		states = append(states, st)
	}
	m.mu.RUnlock()

	result := make([]Discovery, 0, len(states))
	for _, st := range states {
		snap := st.snapshot()
		if !snap.Enabled || snap.Manifest == nil || snap.Manifest.UI == nil {
			continue
		}
		result = append(result, Discovery{
			ID:    snap.ID,
			Label: snap.Manifest.UI.Label,
			Icon:  snap.Manifest.UI.Icon,
			Path:  "/plugin/" + snap.ID,
			Entry: "/api/v4/plugin-assets/" + snap.ID + "/" + path.Base(snap.Manifest.UI.Entry),
		})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Install unpacks an uploaded archive. The manifest must be at its root. A new
// plugin lands disabled unless opts.Enable is set. Overwrite stops the old
// process and replaces content, but keeps the plugin schema and data.
func (m *Manager) Install(ctx context.Context, r io.Reader, opts InstallOptions) (PluginState, error) {
	m.installMu.Lock()
	defer m.installMu.Unlock()

	if err := os.MkdirAll(m.root, 0o700); err != nil {
		return PluginState{}, err
	}

	tempDir, err := os.MkdirTemp(m.root, ".install-")
	if err != nil {
		return PluginState{}, err
	}
	defer os.RemoveAll(tempDir)

	if err := ExtractArchive(tempDir, &maxReader{r: r, max: MaxUploadBytes}); err != nil {
		return PluginState{}, fmt.Errorf("failed to unpack plugin archive: %w", err)
	}

	// Root only. A wrapper directory is rejected.
	if _, err := os.Stat(filepath.Join(tempDir, ManifestFilename)); err != nil {
		return PluginState{}, fmt.Errorf("%s must be at the archive root", ManifestFilename)
	}

	manifest, err := ReadManifest(tempDir)
	if err != nil {
		return PluginState{}, err
	}
	if err := ensureEntrypointExecutable(tempDir, manifest); err != nil {
		return PluginState{}, err
	}
	manifest, err = LoadManifest(tempDir)
	if err != nil {
		return PluginState{}, err
	}

	target := filepath.Join(m.root, manifest.ID)
	m.mu.RLock()
	existing := m.plugins[manifest.ID]
	m.mu.RUnlock()

	if _, err := os.Stat(target); err == nil && !opts.Overwrite {
		return PluginState{}, fmt.Errorf("%w: %s", ErrAlreadyExists, manifest.ID)
	}

	if existing != nil {
		existing.stop(m.stopTimeout)
	}

	var trash string
	if _, err := os.Stat(target); err == nil {
		trash = filepath.Join(m.root, fmt.Sprintf(".trash-%s-%d", manifest.ID, time.Now().UnixNano()))
		if err := os.Rename(target, trash); err != nil {
			return PluginState{}, fmt.Errorf("failed to move existing content aside: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return PluginState{}, err
	}

	if err := os.Rename(tempDir, target); err != nil {
		if trash != "" {
			_ = os.Rename(trash, target)
		}
		return PluginState{}, fmt.Errorf("failed to install plugin content: %w", err)
	}

	// Upload always lands disabled unless the admin explicitly asked to enable
	// it in the same request.
	if m.store != nil {
		if err := m.store.SetEnabled(ctx, manifest.ID, opts.Enable); err != nil {
			_ = os.RemoveAll(target)
			if trash != "" {
				_ = os.Rename(trash, target)
			}
			return PluginState{}, fmt.Errorf("failed to persist plugin state: %w", err)
		}
	}

	st := &PluginState{
		ID:       manifest.ID,
		Enabled:  opts.Enable,
		Manifest: manifest,
		dir:      target,
	}
	m.mu.Lock()
	m.plugins[manifest.ID] = st
	m.mu.Unlock()

	if trash != "" {
		_ = os.RemoveAll(trash)
	}

	if opts.Enable {
		if err := m.start(st); err != nil {
			return st.snapshot(), err
		}
	}
	return st.snapshot(), nil
}

// SetEnabled flips the database flag and starts or stops the process. Enabling
// provisions the schema and starts the DB relay; disabling stops both and keeps
// content and schema. A failed start leaves the flag enabled and the error on
// the state.
func (m *Manager) SetEnabled(ctx context.Context, id string, enabled bool) error {
	m.mu.RLock()
	st := m.plugins[id]
	m.mu.RUnlock()
	if st == nil {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}

	if m.store != nil {
		if err := m.store.SetEnabled(ctx, id, enabled); err != nil {
			return err
		}
	}

	st.mu.Lock()
	st.Enabled = enabled
	st.mu.Unlock()

	if !enabled {
		st.stop(m.stopTimeout)
		st.mu.Lock()
		st.Err = ""
		st.mu.Unlock()
		return nil
	}

	if st.Manifest == nil {
		err := fmt.Errorf("content missing: %s", filepath.Join(m.root, id))
		st.mu.Lock()
		st.Err = err.Error()
		st.mu.Unlock()
		return err
	}
	return m.start(st)
}

// Uninstall removes content, the database record, and the plugin schema. It is
// deliberately not a disable: nothing of the plugin remains. The schema drop
// happens before content and the enable row are removed.
func (m *Manager) Uninstall(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("invalid plugin id %q", id)
	}

	m.mu.Lock()
	st := m.plugins[id]
	delete(m.plugins, id)
	m.mu.Unlock()

	if st != nil {
		st.stop(m.stopTimeout)
	}
	if m.database != nil {
		if err := m.database.Drop(ctx, id); err != nil {
			return fmt.Errorf("drop plugin database: %w", err)
		}
	}
	if err := os.RemoveAll(filepath.Join(m.root, id)); err != nil {
		return err
	}
	if m.store != nil {
		if err := m.store.Delete(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// Proxy forwards the request to the plugin process. Client identity headers,
// cookies and authorization are stripped, then a signed identity payload is
// injected. The signing key is not exposed to plugins, so the private Unix
// socket is the trust boundary; plugins cannot verify the signature.
func (m *Manager) Proxy(id string, claims map[string]any) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.RLock()
		st := m.plugins[id]
		m.mu.RUnlock()
		if st == nil {
			writeProxyError(w, http.StatusNotFound, "plugin not found")
			return
		}

		st.mu.RLock()
		running := st.Running
		proxy := st.proxy
		st.mu.RUnlock()
		if !running || proxy == nil {
			writeProxyError(w, http.StatusBadGateway, "plugin is not running")
			return
		}

		for key := range r.Header {
			lower := strings.ToLower(key)
			if strings.HasPrefix(lower, "x-cloudreve-") || lower == "cookie" || lower == "authorization" {
				r.Header.Del(key)
			}
		}

		payload, err := json.Marshal(claims)
		if err != nil {
			writeProxyError(w, http.StatusInternalServerError, "failed to encode identity")
			return
		}
		// The signing key is not passed to plugins, so the signature is not
		// verifiable there. Plugins must treat the private Unix socket as the
		// trust boundary; the guide references this comment.
		r.Header.Set("X-Cloudreve-Identity", base64.RawURLEncoding.EncodeToString(payload))
		r.Header.Set("X-Cloudreve-Identity-Signature", hex.EncodeToString(m.signIdentity(id, payload)))

		proxy.ServeHTTP(w, r)
	})
}

// OpenAsset opens a file below the UI entry's directory. Assets are public
// code; no identity is involved.
func (m *Manager) OpenAsset(id, name string) (io.ReadSeekCloser, string, error) {
	m.mu.RLock()
	st := m.plugins[id]
	m.mu.RUnlock()
	if st == nil {
		return nil, "", ErrNotFound
	}

	st.mu.RLock()
	manifest := st.Manifest
	dir := st.dir
	st.mu.RUnlock()
	if manifest == nil || manifest.UI == nil {
		return nil, "", fmt.Errorf("%w: plugin %q has no UI", ErrNotFound, id)
	}

	uiDir := filepath.Dir(filepath.Join(dir, filepath.FromSlash(manifest.UI.Entry)))
	target, err := safeJoin(uiDir, name)
	if err != nil {
		return nil, "", err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, "", err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, "", fmt.Errorf("%w: not a file", ErrNotFound)
	}
	return f, info.Name(), nil
}

func (m *Manager) startDatabase(pluginID string) ([]string, Relay, error) {
	if m.database == nil {
		return nil, nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := m.database.Provision(ctx, pluginID); err != nil {
		return nil, nil, err
	}
	relay, err := m.database.StartRelay(context.Background(), pluginID)
	if err != nil {
		return nil, nil, err
	}
	return relay.Env(), relay, nil
}

// start starts one plugin process. The child runs in the plugin content
// directory, gets HOME there, receives the inherited Unix socket on fd 3, and
// must not store durable state in the content directory. SIGTERM asks it to
// stop; it is killed after StopTimeout. stdout/stderr are appended to
// .runtime/<id>.log.
func (m *Manager) start(st *PluginState) error {
	st.mu.Lock()
	if st.Manifest == nil {
		err := errors.New(st.Err)
		st.mu.Unlock()
		return err
	}
	if st.cmd != nil {
		st.mu.Unlock()
		return nil
	}
	st.Running = false
	st.Err = ""
	manifest := st.Manifest
	dir := st.dir
	st.mu.Unlock()

	if err := os.MkdirAll(m.runtimeDir, 0o700); err != nil {
		st.setErr(err)
		return err
	}
	socket := m.socketPath(st.ID)
	_ = os.Remove(socket)

	listener, err := net.Listen("unix", socket)
	if err != nil {
		st.setErr(fmt.Errorf("failed to bind plugin socket: %w", err))
		return err
	}
	unixListener, ok := listener.(*net.UnixListener)
	if !ok {
		listener.Close()
		err := errors.New("listener is not a unix listener")
		st.setErr(err)
		return err
	}
	// The child owns the listening socket. Keep the pathname alive after the
	// parent closes its copy.
	unixListener.SetUnlinkOnClose(false)
	socketFile, err := unixListener.File()
	listener.Close()
	if err != nil {
		st.setErr(err)
		return err
	}

	logPath := filepath.Join(m.runtimeDir, st.ID+".log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		socketFile.Close()
		_ = os.Remove(socket)
		st.setErr(err)
		return err
	}

	dbEnv, relay, err := m.startDatabase(st.ID)
	if err != nil {
		socketFile.Close()
		logFile.Close()
		_ = os.Remove(socket)
		st.setErr(fmt.Errorf("plugin database: %w", err))
		return err
	}

	cmd := exec.Command(filepath.Join(dir, filepath.FromSlash(manifest.Entrypoint)))
	cmd.Dir = dir
	// This is the complete child environment contract. The plugin guide
	// references this block instead of duplicating the list.
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + os.TempDir(),
		"CLOUDREVE_PLUGIN_ID=" + manifest.ID,
		"CLOUDREVE_PLUGIN_ROOT=" + dir,
		"CLOUDREVE_PLUGIN_SOCKET=" + socket,
		"CLOUDREVE_PLUGIN_SOCKET_FD=3",
		"CLOUDREVE_PLUGIN_SECRET=" + m.pluginSecret(manifest.ID),
		"CLOUDREVE_CORE_URL=" + m.coreURL,
	}
	cmd.Env = append(cmd.Env, dbEnv...)
	cmd.ExtraFiles = []*os.File{socketFile}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	configureProcess(cmd)

	if err := cmd.Start(); err != nil {
		socketFile.Close()
		logFile.Close()
		_ = os.Remove(socket)
		if relay != nil {
			_ = relay.Close()
		}
		st.setErr(fmt.Errorf("failed to spawn plugin: %w", err))
		return err
	}
	// The child owns the duplicate descriptor; the parent copy is no longer
	// needed.
	socketFile.Close()

	done := make(chan struct{})
	st.mu.Lock()
	st.cmd = cmd
	st.socket = socket
	st.done = done
	st.logFile = logFile
	st.relay = relay
	st.stopping = false
	st.mu.Unlock()

	go func() {
		err := cmd.Wait()
		st.mu.Lock()
		if st.cmd == cmd {
			st.exitErr = err
		}
		close(done)
		st.mu.Unlock()
	}()

	if err := waitReady(done, socket, m.startTimeout); err != nil {
		signalTerminate(cmd.Process)
		select {
		case <-done:
		case <-time.After(m.stopTimeout):
			signalKill(cmd.Process)
			<-done
		}
		_ = os.Remove(socket)
		st.mu.Lock()
		st.cmd = nil
		st.socket = ""
		st.done = nil
		st.Running = false
		st.Err = err.Error()
		st.logFile = nil
		st.relay = nil
		st.mu.Unlock()
		logFile.Close()
		if relay != nil {
			_ = relay.Close()
		}
		return err
	}

	st.mu.Lock()
	st.Running = true
	st.Err = ""
	st.proxy = newUnixProxy(socket)
	st.mu.Unlock()

	m.logger.Info("Plugin %q started on %s.", st.ID, socket)
	go st.watch(cmd, done)
	return nil
}

// watch records the process exit. It closes the log and relay, removes the
// socket, and does not restart the plugin.
func (st *PluginState) watch(cmd *exec.Cmd, done <-chan struct{}) {
	<-done

	st.mu.Lock()
	if st.cmd != cmd {
		st.mu.Unlock()
		return
	}
	exitErr := st.exitErr
	wasStopping := st.stopping
	socket := st.socket
	logFile := st.logFile
	relay := st.relay
	st.cmd = nil
	st.socket = ""
	st.done = nil
	st.proxy = nil
	st.logFile = nil
	st.relay = nil
	st.Running = false
	if !wasStopping {
		if exitErr != nil {
			st.Err = fmt.Sprintf("plugin exited: %s", exitErr)
		} else {
			st.Err = "plugin exited"
		}
	}
	st.mu.Unlock()

	_ = os.Remove(socket)
	if logFile != nil {
		logFile.Close()
	}
	if relay != nil {
		_ = relay.Close()
	}
}

func (st *PluginState) stop(timeout time.Duration) {
	st.mu.Lock()
	cmd := st.cmd
	done := st.done
	if cmd == nil {
		relay := st.relay
		st.relay = nil
		st.Running = false
		st.mu.Unlock()
		if relay != nil {
			_ = relay.Close()
		}
		return
	}
	st.stopping = true
	st.mu.Unlock()

	signalTerminate(cmd.Process)
	select {
	case <-done:
	case <-time.After(timeout):
		signalKill(cmd.Process)
		<-done
	}

	st.mu.Lock()
	if st.cmd == cmd {
		st.cmd = nil
		st.socket = ""
		st.done = nil
		st.proxy = nil
	}
	relay := st.relay
	st.relay = nil
	st.Running = false
	st.stopping = false
	st.mu.Unlock()
	if relay != nil {
		_ = relay.Close()
	}
}

func (st *PluginState) setErr(err error) {
	st.mu.Lock()
	st.Err = err.Error()
	st.Running = false
	st.mu.Unlock()
}

func (st *PluginState) snapshot() PluginState {
	st.mu.RLock()
	defer st.mu.RUnlock()

	snap := PluginState{
		ID:      st.ID,
		Enabled: st.Enabled,
		Running: st.Running,
		Err:     st.Err,
	}
	if st.Manifest != nil {
		manifest := *st.Manifest
		if st.Manifest.UI != nil {
			ui := *st.Manifest.UI
			manifest.UI = &ui
		}
		snap.Manifest = &manifest
	}
	return snap
}

func (m *Manager) socketPath(id string) string {
	socket := filepath.Join(m.runtimeDir, id+".sock")
	if len(socket) < 100 {
		return socket
	}
	sum := sha256.Sum256([]byte(m.root + "\x00" + id))
	dir := filepath.Join(os.TempDir(), "cloudreve-plugin-sockets")
	_ = os.MkdirAll(dir, 0o700)
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".sock")
}

func (m *Manager) signIdentity(id string, payload []byte) []byte {
	mac := hmac.New(sha256.New, m.identityKey)
	mac.Write([]byte("cloudreve-plugin-identity\x00"))
	mac.Write([]byte(id))
	mac.Write([]byte{0})
	mac.Write(payload)
	return mac.Sum(nil)
}

func (m *Manager) pluginSecret(id string) string {
	mac := hmac.New(sha256.New, m.identityKey)
	mac.Write([]byte("cloudreve-plugin-secret\x00"))
	mac.Write([]byte(id))
	return hex.EncodeToString(mac.Sum(nil))
}

func waitReady(done <-chan struct{}, socket string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-done:
			return errors.New("plugin exited before becoming ready")
		default:
		}
		conn, err := net.DialTimeout("unix", socket, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("timed out waiting for the plugin socket")
}

func newUnixProxy(socket string) *httputil.ReverseProxy {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "unix"
			req.Host = ""
		},
		Transport:     transport,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeProxyError(w, http.StatusBadGateway, err.Error())
		},
	}
}

func writeProxyError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": status, "msg": msg})
}

func ensureEntrypointExecutable(dir string, m *Manifest) error {
	target, err := safeJoin(dir, m.Entrypoint)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("entrypoint %q is not a regular file", m.Entrypoint)
	}
	return os.Chmod(target, 0o755)
}
