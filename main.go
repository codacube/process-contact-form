package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"strings"
	"time"
)

type ContactRequest struct {
	Name           string `json:"name"`
	Email          string `json:"email"`
	Service        string `json:"service"`
	Message        string `json:"message"`
	TurnstileToken string `json:"turnstileToken"`
}

func main() {
	initSheetFlag := flag.Bool("init-sheet", false, "Create a Google Sheet with contact form headers and exit")
	sheetTitle := flag.String("sheet-title", defaultSpreadsheetTitle, "Spreadsheet title used with -init-sheet")
	sheetTab := flag.String("sheet-tab", defaultSheetTab, "Worksheet tab name used with -init-sheet")
	flag.Parse()

	if *initSheetFlag {
		if err := initSheet(context.Background(), *sheetTitle, *sheetTab); err != nil {
			logger.Error("Failed to initialize Google Sheet", "error", err)
			os.Exit(1)
		}
		return
	}

	if err := sanityCheck(); err != nil {
		logger.Error("Startup sanity check failed", "error", err)
		os.Exit(1)
	}

	emailLimiter := newEmailRateLimiter(2, 10*time.Minute)

	mux := http.NewServeMux()
	mux.Handle("/contact", contactHandler(emailLimiter))

	// Cloud Run injects the PORT environment variable (default 8080)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	logger.Info("Listening", "port", port, "cloud_run_service", os.Getenv("K_SERVICE"), "cloud_run_revision", os.Getenv("K_REVISION"))
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           requireProxySecret(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("HTTP server stopped unexpectedly", "address", server.Addr, "error", err)
		os.Exit(1)
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// The X-Proxy-Secret header is used to authenticate requests from the
// frontend proxy (sent via <site>/api/contact). If the header is missing
// or incorrect, the request is rejected. It's server to server, so it should not
// be exposed to the public. Cloudflare Workers/Edge will inject this header into
// requests to the backend, and the value is stored in the backend's secret store.
func requireProxySecret(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		expected := strings.TrimSpace(os.Getenv("PROXY_SECRET"))
		if expected == "" {
			logger.Error("PROXY_SECRET is not configured")
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}

		provided := r.Header.Get("X-Proxy-Secret")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			logger.Error("PROXY_SECRET mismatch", "provided_length", len(provided))
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
