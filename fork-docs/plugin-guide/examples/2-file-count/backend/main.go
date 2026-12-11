package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

const (
	coreRequestTimeout = 30 * time.Second
	countInterval      = 5 * time.Minute
	defaultPageSize    = 100
)

type user struct {
	ID     int    `json:"id"`
	Email  string `json:"email"`
	Nick   string `json:"nick"`
	Status string `json:"status"`
}

type userList struct {
	Pagination struct {
		TotalItems int `json:"total_items"`
	} `json:"pagination"`
	Users []user `json:"users"`
}

type fileList struct {
	Pagination struct {
		TotalItems int `json:"total_items"`
	} `json:"pagination"`
}

type userCount struct {
	ID    int    `json:"id"`
	Email string `json:"email"`
	Nick  string `json:"nick"`
	Files int    `json:"files"`
	Delta int    `json:"delta"`
}

type snapshot struct {
	CountedAt   time.Time   `json:"counted_at"`
	HasPrevious bool        `json:"has_previous"`
	Total       int         `json:"total"`
	Users       []userCount `json:"users"`
	Error       string      `json:"error,omitempty"`
}

type coreEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

type coreClient struct {
	baseURL  string
	pluginID string
	secret   string
	client   *http.Client
}

func newCoreClient() *coreClient {
	base := strings.TrimRight(os.Getenv("CLOUDREVE_CORE_URL"), "/")
	if base == "" {
		base = "http://127.0.0.1:5212"
	}
	return &coreClient{
		baseURL:  base,
		pluginID: os.Getenv("CLOUDREVE_PLUGIN_ID"),
		secret:   os.Getenv("CLOUDREVE_PLUGIN_SECRET"),
		client:   &http.Client{Timeout: coreRequestTimeout},
	}
}

func (c *coreClient) post(path string, body any, out any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cloudreve-Plugin-ID", c.pluginID)
	req.Header.Set("X-Cloudreve-Plugin-Secret", c.secret)

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	var envelope coreEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&envelope); err != nil {
		return fmt.Errorf("decode %s response: %w", path, err)
	}
	if envelope.Code != 0 {
		return fmt.Errorf("%s failed: code=%d msg=%s", path, envelope.Code, envelope.Msg)
	}
	if out == nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return nil
	}
	return json.Unmarshal(envelope.Data, out)
}

func (c *coreClient) activeUsers() ([]user, error) {
	var users []user
	for page := 1; ; page++ {
		var result userList
		err := c.post("/api/v4/admin/user", map[string]any{
			"page":      page,
			"page_size": defaultPageSize,
			"conditions": map[string]string{
				"user_status": "active",
			},
		}, &result)
		if err != nil {
			return nil, err
		}
		users = append(users, result.Users...)
		if len(result.Users) == 0 || page*defaultPageSize >= result.Pagination.TotalItems {
			break
		}
	}
	return users, nil
}

func (c *coreClient) fileCount(userID int) (int, error) {
	var result fileList
	err := c.post("/api/v4/admin/file", map[string]any{
		"page":      1,
		"page_size": 1,
		"conditions": map[string]string{
			"file_user": strconv.Itoa(userID),
		},
	}, &result)
	if err != nil {
		return 0, err
	}
	return result.Pagination.TotalItems, nil
}

func openPluginDB() (*sql.DB, error) {
	host := os.Getenv("CLOUDREVE_PLUGIN_DB_HOST")
	port := os.Getenv("CLOUDREVE_PLUGIN_DB_PORT")
	user := os.Getenv("CLOUDREVE_PLUGIN_DB_USER")
	name := os.Getenv("CLOUDREVE_PLUGIN_DB_NAME")
	sslMode := os.Getenv("CLOUDREVE_PLUGIN_DB_SSLMODE")
	if host == "" || user == "" || name == "" {
		return nil, errors.New("plugin database environment is missing")
	}
	if port == "" {
		port = "5432"
	}
	if sslMode == "" {
		sslMode = "disable"
	}

	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s dbname=%s sslmode=%s",
		host, port, user, name, sslMode,
	)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

type counter struct {
	client *coreClient
	db     *sql.DB

	refreshMu sync.Mutex
	mu        sync.RWMutex
	current   snapshot
}

func newCounter(client *coreClient, db *sql.DB) *counter {
	return &counter{
		client: client,
		db:     db,
		current: snapshot{
			Users: []userCount{},
		},
	}
}

func (c *counter) init(ctx context.Context) error {
	if _, err := c.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS file_count_users (
			user_id integer PRIMARY KEY,
			files integer NOT NULL,
			counted_at timestamptz NOT NULL
		)`); err != nil {
		return err
	}
	_, err := c.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS file_count_state (
			id integer PRIMARY KEY CHECK (id = 1),
			last_counted_at timestamptz NOT NULL
		)`)
	return err
}

func (c *counter) loadPrevious(ctx context.Context) (map[int]int, bool, error) {
	previous := make(map[int]int)
	rows, err := c.db.QueryContext(ctx, `SELECT user_id, files FROM file_count_users`)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var userID, files int
		if err := rows.Scan(&userID, &files); err != nil {
			return nil, false, err
		}
		previous[userID] = files
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}

	var countedAt time.Time
	err = c.db.QueryRowContext(ctx, `SELECT last_counted_at FROM file_count_state WHERE id = 1`).Scan(&countedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return previous, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return previous, true, nil
}

func (c *counter) save(ctx context.Context, counts map[int]int, countedAt time.Time) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM file_count_users`); err != nil {
		return err
	}
	for userID, files := range counts {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO file_count_users (user_id, files, counted_at) VALUES ($1, $2, $3)`,
			userID, files, countedAt,
		); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO file_count_state (id, last_counted_at) VALUES (1, $1)
		 ON CONFLICT (id) DO UPDATE SET last_counted_at = EXCLUDED.last_counted_at`,
		countedAt,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *counter) refresh() (snapshot, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), coreRequestTimeout)
	defer cancel()

	previous, hasPrevious, err := c.loadPrevious(ctx)
	if err != nil {
		c.setError(fmt.Errorf("read previous counts: %w", err))
		return c.snapshot(), err
	}

	users, err := c.client.activeUsers()
	if err != nil {
		c.setError(err)
		return c.snapshot(), err
	}

	next := make(map[int]int, len(users))
	for _, u := range users {
		count, err := c.client.fileCount(u.ID)
		if err != nil {
			c.setError(fmt.Errorf("count files for user %d: %w", u.ID, err))
			return c.snapshot(), err
		}
		next[u.ID] = count
	}

	result := snapshot{
		CountedAt:   time.Now().UTC(),
		HasPrevious: hasPrevious,
		Users:       make([]userCount, 0, len(users)),
	}
	for _, u := range users {
		count := next[u.ID]
		delta := 0
		if hasPrevious {
			delta = count - previous[u.ID]
		}
		result.Total += count
		result.Users = append(result.Users, userCount{
			ID:    u.ID,
			Email: u.Email,
			Nick:  u.Nick,
			Files: count,
			Delta: delta,
		})
	}

	if err := c.save(ctx, next, result.CountedAt); err != nil {
		c.setError(fmt.Errorf("save counts: %w", err))
		return c.snapshot(), err
	}

	c.mu.Lock()
	c.current = result
	c.mu.Unlock()
	return result, nil
}

func (c *counter) setError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.current.Error = err.Error()
}

func (c *counter) snapshot() snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	result := c.current
	result.Users = append([]userCount(nil), c.current.Users...)
	return result
}

func (c *counter) run(stop <-chan struct{}) {
	if _, err := c.refresh(); err != nil {
		log.Printf("initial count failed: %s", err)
	}
	ticker := time.NewTicker(countInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if _, err := c.refresh(); err != nil {
				log.Printf("scheduled count failed: %s", err)
			}
		case <-stop:
			return
		}
	}
}

func main() {
	db, err := openPluginDB()
	if err != nil {
		log.Fatalf("plugin database: %s", err)
	}
	defer db.Close()

	counter := newCounter(newCoreClient(), db)
	initCtx, cancelInit := context.WithTimeout(context.Background(), 15*time.Second)
	if err := counter.init(initCtx); err != nil {
		cancelInit()
		log.Fatalf("initialize plugin database: %s", err)
	}
	cancelInit()

	fd := 3
	if raw := os.Getenv("CLOUDREVE_PLUGIN_SOCKET_FD"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			fd = parsed
		}
	}
	socket := os.NewFile(uintptr(fd), "plugin-socket")
	if socket == nil {
		log.Fatal("plugin socket fd is missing")
	}
	listener, err := net.FileListener(socket)
	_ = socket.Close()
	if err != nil {
		log.Fatalf("cannot listen on inherited socket: %s", err)
	}

	stop := make(chan struct{})
	go counter.run(stop)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, counter.snapshot())
	})
	mux.HandleFunc("/count", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POST required"})
			return
		}
		result, err := counter.refresh()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigs
		close(stop)
		_ = listener.Close()
	}()

	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve failed: %s", err)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
