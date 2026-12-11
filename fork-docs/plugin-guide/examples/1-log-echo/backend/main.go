package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const defaultLogPath = "/tmp/log_echo.log"

type logger struct {
	mu   sync.Mutex
	file *os.File
	path string
}

func newLogger(path string) (*logger, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	return &logger{file: f, path: path}, nil
}

func (l *logger) write(format string, args ...any) {
	line := fmt.Sprintf("%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
	l.mu.Lock()
	_, _ = l.file.WriteString(line)
	l.mu.Unlock()
}

func (l *logger) close() {
	l.mu.Lock()
	_ = l.file.Close()
	l.mu.Unlock()
}

func (l *logger) tail(n int) ([]string, error) {
	if n <= 0 {
		n = 200
	}
	if n > 1000 {
		n = 1000
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	data, err := os.ReadFile(l.path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return []string{}, nil
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines, nil
}

func main() {
	path := os.Getenv("PLUGIN_LOG_PATH")
	if path == "" {
		path = defaultLogPath
	}
	log, err := newLogger(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot open log: %s\n", err)
		os.Exit(1)
	}
	defer log.close()

	fd := 3
	if raw := os.Getenv("CLOUDREVE_PLUGIN_SOCKET_FD"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			fd = parsed
		}
	}
	socket := os.NewFile(uintptr(fd), "plugin-socket")
	if socket == nil {
		fmt.Fprintln(os.Stderr, "plugin socket fd is missing")
		os.Exit(1)
	}
	listener, err := net.FileListener(socket)
	_ = socket.Close()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot listen on inherited socket: %s\n", err)
		os.Exit(1)
	}

	log.write("plugin started pid=%d log=%s", os.Getpid(), path)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/log", func(w http.ResponseWriter, r *http.Request) {
		n := 200
		if raw := r.URL.Query().Get("tail"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil {
				n = parsed
			}
		}
		lines, err := log.tail(n)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"path":  log.path,
			"lines": lines,
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.write("%s %s", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				log.write("heartbeat")
			case <-stop:
				return
			}
		}
	}()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigs
		log.write("plugin stopping")
		close(stop)
		_ = listener.Close()
	}()

	server := &http.Server{Handler: mux}
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "serve failed: %s\n", err)
		log.write("serve failed: %s", err)
	}
}
