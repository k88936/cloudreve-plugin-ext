package plugin

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// SQLExecer is the small slice of the core database client needed to
// provision a plugin schema.
type SQLExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Database provisions plugin databases and starts their access relays. It is
// used only when core itself uses Postgres; there is no SQLite plugin database.
// Isolation is schema-only: plugin_<id> plus public on search_path, with no
// per-plugin role. Disable and overwrite keep the schema; uninstall drops it.
// Use PostgreSQL $1 placeholders; the relay does not rewrite ? placeholders.
type Database interface {
	Provision(ctx context.Context, pluginID string) error
	StartRelay(ctx context.Context, pluginID string) (Relay, error)
	Drop(ctx context.Context, pluginID string) error
}

// Relay is a running per-plugin database endpoint.
type Relay interface {
	Env() []string
	Close() error
}

// PostgresDatabase creates one schema per plugin and exposes it through a
// per-plugin unix-socket wire relay.
type PostgresDatabase struct {
	exec       SQLExecer
	connString string
	runtimeDir string
	logger     logging.Logger
}

// NewPostgresDatabase creates a Postgres database provisioner/relay.
func NewPostgresDatabase(exec SQLExecer, connString, runtimeDir string, logger logging.Logger) *PostgresDatabase {
	return &PostgresDatabase{
		exec:       exec,
		connString: connString,
		runtimeDir: runtimeDir,
		logger:     logger,
	}
}

// Provision creates the plugin schema. The plugin's unqualified SQL resolves
// there because the relay injects search_path. There is no per-plugin role;
// schema separation is data organization, not a security boundary. The plugin
// can still reach core tables in public.
func (d *PostgresDatabase) Provision(ctx context.Context, pluginID string) error {
	if !validID(pluginID) {
		return fmt.Errorf("invalid plugin id %q", pluginID)
	}
	_, err := d.exec.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoteIdent("plugin_"+pluginID))
	if err != nil {
		return fmt.Errorf("create plugin schema: %w", err)
	}
	return nil
}

// Drop removes the plugin schema and everything in it.
func (d *PostgresDatabase) Drop(ctx context.Context, pluginID string) error {
	if !validID(pluginID) {
		return fmt.Errorf("invalid plugin id %q", pluginID)
	}
	_, err := d.exec.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+quoteIdent("plugin_"+pluginID)+" CASCADE")
	if err != nil {
		return fmt.Errorf("drop plugin schema: %w", err)
	}
	return nil
}

// StartRelay starts a Postgres endpoint for one plugin. The listener is a unix
// socket named .s.PGSQL.5432 inside a per-plugin directory so ordinary
// Postgres drivers can connect with host=<dir> port=5432.
func (d *PostgresDatabase) StartRelay(ctx context.Context, pluginID string) (Relay, error) {
	if !validID(pluginID) {
		return nil, fmt.Errorf("invalid plugin id %q", pluginID)
	}

	dir := filepath.Join(d.runtimeDir, pluginID+".db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create relay directory: %w", err)
	}
	socket := filepath.Join(dir, ".s.PGSQL.5432")
	_ = os.Remove(socket)

	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen on relay socket: %w", err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("chmod relay socket: %w", err)
	}

	relayCtx, cancel := context.WithCancel(ctx)
	r := &postgresRelay{
		listener:   listener,
		ctx:        relayCtx,
		cancel:     cancel,
		connString: d.connString,
		schema:     "plugin_" + pluginID,
		dir:        dir,
		logger:     d.logger,
	}
	go r.accept()

	d.logger.Info("Plugin %q DB relay listening on %s.", pluginID, socket)
	return r, nil
}

// postgresRelay forwards PostgreSQL protocol messages. It does not inspect or
// rewrite SQL; the only startup change is search_path injection.
type postgresRelay struct {
	listener   net.Listener
	ctx        context.Context
	cancel     context.CancelFunc
	connString string
	schema     string
	dir        string
	logger     logging.Logger

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// Env is the complete database environment contract passed to a plugin. The
// plugin guide points here instead of copying variable names.
func (r *postgresRelay) Env() []string {
	return []string{
		"CLOUDREVE_PLUGIN_DB_HOST=" + r.dir,
		"CLOUDREVE_PLUGIN_DB_PORT=5432",
		"CLOUDREVE_PLUGIN_DB_USER=" + r.schema,
		"CLOUDREVE_PLUGIN_DB_NAME=" + r.schema,
		"CLOUDREVE_PLUGIN_DB_SSLMODE=disable",
		"CLOUDREVE_PLUGIN_DB_SCHEMA=" + r.schema,
	}
}

func (r *postgresRelay) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	r.mu.Unlock()

	r.cancel()
	err := r.listener.Close()
	r.wg.Wait()
	_ = os.RemoveAll(r.dir)
	return err
}

func (r *postgresRelay) accept() {
	for {
		conn, err := r.listener.Accept()
		if err != nil {
			return
		}

		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			_ = conn.Close()
			return
		}
		r.wg.Add(1)
		r.mu.Unlock()

		go func() {
			defer r.wg.Done()
			r.handle(conn)
		}()
	}
}

func (r *postgresRelay) handle(pluginConn net.Conn) {
	defer pluginConn.Close()

	backend, startup, cancelRequest, err := receiveStartup(pluginConn)
	if err != nil {
		r.logger.Debug("Plugin DB relay startup failed: %s", err)
		return
	}
	if cancelRequest != nil {
		r.cancelBackend(cancelRequest.ProcessID, cancelRequest.SecretKey)
		return
	}
	if startup == nil {
		return
	}

	hijacked, err := r.connectBackend()
	if err != nil {
		r.logger.Warning("Plugin DB relay backend connection failed: %s", err)
		return
	}
	defer hijacked.Conn.Close()

	if err := sendStartup(backend, hijacked); err != nil {
		r.logger.Debug("Plugin DB relay handshake failed: %s", err)
		return
	}

	r.proxy(pluginConn, hijacked.Conn, backend)
}

func receiveStartup(conn net.Conn) (*pgproto3.Backend, *pgproto3.StartupMessage, *pgproto3.CancelRequest, error) {
	backend := pgproto3.NewBackend(conn, conn)
	for {
		msg, err := backend.ReceiveStartupMessage()
		if err != nil {
			return nil, nil, nil, err
		}

		switch m := msg.(type) {
		case *pgproto3.SSLRequest:
			if _, err := conn.Write([]byte{'N'}); err != nil {
				return nil, nil, nil, err
			}
		case *pgproto3.GSSEncRequest:
			if _, err := conn.Write([]byte{'N'}); err != nil {
				return nil, nil, nil, err
			}
		case *pgproto3.CancelRequest:
			return backend, nil, m, nil
		case *pgproto3.StartupMessage:
			return backend, m, nil, nil
		default:
			return nil, nil, nil, fmt.Errorf("unexpected startup message %T", msg)
		}
	}
}

// cancelBackend forwards a PostgreSQL cancellation request to the real server.
// The plugin only knows the backend PID and secret the relay sent during
// startup, so the relay opens a separate short-lived connection and replays the
// request there.
func (r *postgresRelay) cancelBackend(processID, secretKey uint32) {
	cfg, err := pgconn.ParseConfig(r.connString)
	if err != nil {
		r.logger.Warning("Plugin DB relay cannot parse cancellation config: %s", err)
		return
	}

	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()

	network, address := pgconn.NetworkAddress(cfg.Host, cfg.Port)
	conn, err := cfg.DialFunc(ctx, network, address)
	if err != nil {
		r.logger.Debug("Plugin DB relay cancellation dial failed: %s", err)
		return
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	packet, err := (&pgproto3.CancelRequest{ProcessID: processID, SecretKey: secretKey}).Encode(nil)
	if err != nil {
		r.logger.Debug("Plugin DB relay cancellation encode failed: %s", err)
		return
	}
	if _, err := conn.Write(packet); err != nil {
		r.logger.Debug("Plugin DB relay cancellation write failed: %s", err)
		return
	}

	// PostgreSQL closes the cancellation connection after processing it.
	_, _ = conn.Read(make([]byte, 1))
}

func (r *postgresRelay) connectBackend() (*pgconn.HijackedConn, error) {
	cfg, err := pgconn.ParseConfig(r.connString)
	if err != nil {
		return nil, err
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = make(map[string]string)
	}
	options := strings.TrimSpace(cfg.RuntimeParams["options"])
	searchPath := "-c search_path=" + r.schema + ",public"
	if options == "" {
		options = searchPath
	} else {
		options += " " + searchPath
	}
	cfg.RuntimeParams["options"] = options

	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()

	pgConn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pgConn.SyncConn(ctx); err != nil {
		_ = pgConn.Close(ctx)
		return nil, err
	}

	hijacked, err := pgConn.Hijack()
	if err != nil {
		return nil, err
	}
	return hijacked, nil
}

func sendStartup(backend *pgproto3.Backend, hijacked *pgconn.HijackedConn) error {
	backend.Send(&pgproto3.AuthenticationOk{})
	for name, value := range hijacked.ParameterStatuses {
		backend.Send(&pgproto3.ParameterStatus{Name: name, Value: value})
	}
	backend.Send(&pgproto3.BackendKeyData{
		ProcessID: hijacked.PID,
		SecretKey: hijacked.SecretKey,
	})
	txStatus := hijacked.TxStatus
	if txStatus == 0 {
		txStatus = 'I'
	}
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: txStatus})
	return backend.Flush()
}

func (r *postgresRelay) proxy(pluginConn, backendConn net.Conn, pluginBackend *pgproto3.Backend) {
	backendFrontend := pgproto3.NewFrontend(backendConn, backendConn)
	done := make(chan struct{}, 2)

	go func() {
		for {
			msg, err := pluginBackend.Receive()
			if err != nil {
				break
			}
			backendFrontend.Send(msg)
			if err := backendFrontend.Flush(); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()

	go func() {
		for {
			msg, err := backendFrontend.Receive()
			if err != nil {
				break
			}
			pluginBackend.Send(msg)
			if err := pluginBackend.Flush(); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()

	<-done
	_ = backendConn.Close()
	_ = pluginConn.Close()
	<-done
}

func quoteIdent(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

var _ Database = (*PostgresDatabase)(nil)
var _ Relay = (*postgresRelay)(nil)
