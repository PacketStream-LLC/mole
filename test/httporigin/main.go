// Command httporigin is the HTTP origin of the containerized HTTP end-to-end test. It
// listens on MOLE_HTTP_LISTEN (default ":8088") and serves a fixed body. In the compose
// topology its port is not published, so it is reachable only through the tunnel.
package main

import (
	"log"
	"net/http"
	"os"
)

// Body is the response served at "/".
const Body = "mole-http-origin OK\n"

func main() {
	addr := os.Getenv("MOLE_HTTP_LISTEN")
	if addr == "" {
		addr = ":8088"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(Body))
	})
	log.Printf("httporigin: listening on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("httporigin: %v", err)
	}
}
