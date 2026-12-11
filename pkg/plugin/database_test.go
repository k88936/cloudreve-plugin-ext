package plugin

import (
	"context"
	"database/sql"
	"testing"

	"github.com/cloudreve/Cloudreve/v4/pkg/logging"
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
}
