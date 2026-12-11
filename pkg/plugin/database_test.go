package plugin

import (
	"context"
	"database/sql"
	"net"
	"testing"

	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
	"github.com/jackc/pgx/v5/pgproto3"
)

type fakeSQLExecer struct {
	query string
}

func (f *fakeSQLExecer) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	f.query = query
	return nil, nil
}

func TestPostgresDatabaseProvision(t *testing.T) {
	exec := &fakeSQLExecer{}
	db := NewPostgresDatabase(exec, "", t.TempDir(), logging.NewConsoleLogger(logging.LevelError))

	if err := db.Provision(context.Background(), "demo"); err != nil {
		t.Fatalf("provision failed: %v", err)
	}
	if want := `CREATE SCHEMA IF NOT EXISTS "plugin_demo"`; exec.query != want {
		t.Fatalf("query = %q, want %q", exec.query, want)
	}

	if err := db.Drop(context.Background(), "demo"); err != nil {
		t.Fatalf("drop failed: %v", err)
	}
	if want := `DROP SCHEMA IF EXISTS "plugin_demo" CASCADE`; exec.query != want {
		t.Fatalf("query = %q, want %q", exec.query, want)
	}

	if err := db.Provision(context.Background(), "../escape"); err == nil {
		t.Fatal("invalid plugin id accepted")
	}
	if err := db.Provision(context.Background(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil {
		t.Fatal("overlong plugin id accepted")
	}
}

func TestReceiveStartupCancelRequest(t *testing.T) {
	server, client := net.Pipe()
	defer server.Close()
	defer client.Close()

	packet, err := (&pgproto3.CancelRequest{ProcessID: 42, SecretKey: 99}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = client.Write(packet)
	}()

	_, startup, cancel, err := receiveStartup(server)
	if err != nil {
		t.Fatalf("receiveStartup failed: %v", err)
	}
	if startup != nil {
		t.Fatal("startup message returned for a cancellation request")
	}
	if cancel == nil || cancel.ProcessID != 42 || cancel.SecretKey != 99 {
		t.Fatalf("cancel = %+v, want pid 42 secret 99", cancel)
	}
}
