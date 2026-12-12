// The plugin contract requires an executable that becomes ready on the
// inherited Unix socket. This plugin has no endpoints; the application only
// uses its UI bundle. The process exists so the manager can start it, and it
// answers /health so readiness and logs behave like the other examples.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
)

const settingsFile = "settings.json"

type settings struct {
	Greeting string `json:"greeting"`
}

var settingsMu sync.Mutex

func loadSettings() settings {
	var s settings
	raw, err := os.ReadFile(settingsFile)
	if err == nil {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func saveSettings(s settings) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(settingsFile, raw, 0o600)
}

func main() {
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

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/settings", func(w http.ResponseWriter, r *http.Request) {
		settingsMu.Lock()
		defer settingsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(loadSettings())
		case http.MethodPut:
			var s settings
			if err := json.NewDecoder(r.Body).Decode(&s); err != nil {
				http.Error(w, "invalid settings", http.StatusBadRequest)
				return
			}
			if err := saveSettings(s); err != nil {
				http.Error(w, "cannot save settings", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(s)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigs
		_ = listener.Close()
	}()

	server := &http.Server{Handler: mux}
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "serve failed: %s\n", err)
		os.Exit(1)
	}
}
