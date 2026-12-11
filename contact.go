package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
)

type errorResponse struct {
	Error string `json:"error"`
}

type contactSuccessResponse struct {
	Sent bool `json:"sent"`
}

func contactHandler(limiter *emailRateLimiter) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		if r.Method != http.MethodPost {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Best-effort client IP for logging only — never fails or rejects the request
		clientIP := getClientIP(r)
		if clientIP == "" {
			clientIP = strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0])
		}
		if clientIP == "" {
			clientIP = r.RemoteAddr
		}
		logger.Info("Received contact request", "ip", clientIP, "method", r.Method, "path", r.URL.Path)

		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		var req ContactRequest
		decoder := json.NewDecoder(r.Body)
		if err := decoder.Decode(&req); err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "Request body is too large"})
				return
			}
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Invalid JSON payload"})
			return
		}
		if err := decoder.Decode(&struct{}{}); err != io.EOF {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, errorResponse{Error: "Request body is too large"})
				return
			}
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Invalid JSON payload"})
			return
		}

		if err := validateContactRequest(req); err != nil {
			writeJSON(w, http.StatusBadRequest, errorResponse{Error: err.Error()})
			return
		}

		if limiter != nil && !limiter.Allow(req.Email) {
			logger.Warn("Email submission rate limit exceeded", "email", req.Email)
			writeJSON(w, http.StatusTooManyRequests, errorResponse{
				Error: "Too many submissions. Please wait a few minutes before trying again.",
			})
			return
		}

		// NOTE: Turnstile verification could also be done in the frontend (Astro server-side) before calling
		// this Cloud Run backend
		if err := verifyTurnstile(r.Context(), req.TurnstileToken); err != nil {
			if errors.Is(err, errInvalidTurnstileToken) {
				logger.Error("Turnstile verification failed", "error", err)
				writeJSON(w, http.StatusBadRequest, errorResponse{Error: "Spam check failed"})
				return
			}

			logger.Error("Turnstile verification unavailable", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, errorResponse{Error: "Spam verification is temporarily unavailable"})
			return
		}

		if err := sendEmail(r.Context(), req); err != nil {
			logger.Error("Failed to send email", "error", err)
			writeJSON(w, http.StatusInternalServerError, errorResponse{Error: "Failed to send message"})
			return
		}

		logger.Info("Email sent successfully")

		recordContactToSheetBestEffort(r.Context(), req)

		writeJSON(w, http.StatusOK, contactSuccessResponse{Sent: true})
	}
}

var (
	errInvalidTurnstileToken = errors.New("invalid Turnstile token")
	errInvalidContactRequest = errors.New("invalid contact request")
	turnstileClient          = &http.Client{Timeout: 5 * time.Second}
)

func validateContactRequest(req ContactRequest) error {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return errors.New("Name is required")
	}
	if len(req.Name) > 200 {
		return errors.New("Name must be 200 characters or fewer")
	}

	email := strings.TrimSpace(req.Email)
	if email == "" {
		return errors.New("Email address is required")
	}
	if len(req.Email) > 254 {
		return errors.New("Email address is too long")
	}
	parsedAddr, err := mail.ParseAddress(req.Email)
	if err != nil || parsedAddr.Address == "" {
		return errors.New("Please enter a valid email address")
	}

	if len(req.Service) > 200 {
		return errors.New("Service must be 200 characters or fewer")
	}

	msg := strings.TrimSpace(req.Message)
	if len(msg) < 10 {
		return errors.New("Message must be at least 10 characters long")
	}
	if len(req.Message) > 10_000 {
		return errors.New("Message must be 10,000 characters or fewer")
	}

	if strings.TrimSpace(req.TurnstileToken) == "" || len(req.TurnstileToken) > 2_048 {
		return errors.New("Security check required. Please complete the verification")
	}

	return nil
}

func verifyTurnstile(ctx context.Context, token string) error {
	if strings.TrimSpace(token) == "" {
		return errInvalidTurnstileToken
	}

	secret := os.Getenv("TURNSTILE_SECRET_KEY")
	if secret == "" {
		return errors.New("TURNSTILE_SECRET_KEY is not configured")
	}

	form := url.Values{
		"secret":   {secret},
		"response": {token},
	}

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		"https://challenges.cloudflare.com/turnstile/v0/siteverify",
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return fmt.Errorf("create Turnstile request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := turnstileClient.Do(req)
	if err != nil {
		return fmt.Errorf("call Turnstile: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Turnstile returned HTTP %d", resp.StatusCode)
	}

	var result struct {
		Success    bool     `json:"success"`
		Action     string   `json:"action"`
		Hostname   string   `json:"hostname"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&result); err != nil {
		return fmt.Errorf("decode Turnstile response: %w", err)
	}
	if !result.Success || result.Action != "contact" {
		return fmt.Errorf("%w: %s", errInvalidTurnstileToken, strings.Join(result.ErrorCodes, ", "))
	}

	expectedHostnames := strings.Fields(os.Getenv("TURNSTILE_HOSTNAMES"))
	if len(expectedHostnames) == 0 {
		return errors.New("TURNSTILE_HOSTNAMES is not configured")
	}

	hostnameAllowed := false
	for _, hostname := range expectedHostnames {
		if result.Hostname == hostname {
			hostnameAllowed = true
			break
		}
	}
	if !hostnameAllowed {
		return fmt.Errorf("%w: unexpected hostname", errInvalidTurnstileToken)
	}

	return nil

}

func sanitizeContactFields(req ContactRequest) (cleanName, cleanEmail, service string, err error) {
	if err := validateContactRequest(req); err != nil {
		return "", "", "", err
	}

	parsedAddr, err := mail.ParseAddress(req.Email)
	if err != nil || parsedAddr.Address == "" {
		return "", "", "", fmt.Errorf("invalid email address")
	}

	cleanEmail = parsedAddr.Address
	cleanName = strings.NewReplacer("\r", "", "\n", "").Replace(req.Name)
	service = strings.NewReplacer("\r", "", "\n", " ").Replace(req.Service)
	if strings.TrimSpace(service) == "" {
		service = "General Inquiry"
	}

	return cleanName, cleanEmail, service, nil
}

func buildContactEmail(workspaceEmail string, req ContactRequest) (string, error) {
	workspaceAddr, err := mail.ParseAddress(workspaceEmail)
	if err != nil || workspaceAddr.Address == "" {
		return "", fmt.Errorf("invalid workspace email address")
	}

	cleanName, cleanEmail, service, err := sanitizeContactFields(req)
	if err != nil {
		return "", err
	}

	// Remove UTF-8 chars if present, remain compliant with RFC 5322 and RFC 2047
	cleanSubject := mime.QEncoding.Encode("utf-8", fmt.Sprintf("New contact message from %s", cleanName))

	return fmt.Sprintf(
		"From: Website Contact <%s>\r\n"+
			"To: %s\r\n"+
			"Reply-To: %s\r\n"+
			"Subject: %s\r\n"+
			"Content-Type: text/plain; charset=\"UTF-8\"\r\n\r\n"+
			"Name: %s\nEmail: %s\nService: %s\n\nMessage: %s",
		workspaceAddr.Address, workspaceAddr.Address, cleanEmail, cleanSubject,
		cleanName, cleanEmail, service, req.Message,
	), nil
}

func buildSheetsFailureAlertEmail(workspaceEmail, spreadsheetID, tabName string, req ContactRequest, sheetErr error) (string, error) {
	workspaceAddr, err := mail.ParseAddress(workspaceEmail)
	if err != nil || workspaceAddr.Address == "" {
		return "", fmt.Errorf("invalid workspace email address")
	}

	cleanName, cleanEmail, service, err := sanitizeContactFields(req)
	if err != nil {
		return "", err
	}

	subject := mime.QEncoding.Encode("utf-8", "[Contact API Alert] Failed to record submission to Google Sheets")

	return fmt.Sprintf(
		"From: Website Contact <%s>\r\n"+
			"To: %s\r\n"+
			"Subject: %s\r\n"+
			"Content-Type: text/plain; charset=\"UTF-8\"\r\n\r\n"+
			"A contact form submission email was sent, but recording the submission to Google Sheets failed.\n\n"+
			"Spreadsheet ID: %s\n"+
			"Tab: %s\n"+
			"Error: %v\n\n"+
			"Submission details (for manual entry):\n"+
			"Timestamp (UTC): %s\n"+
			"Name: %s\n"+
			"Email: %s\n"+
			"Service: %s\n\n"+
			"Message:\n%s",
		workspaceAddr.Address, workspaceAddr.Address, subject,
		spreadsheetID, tabName, sheetErr,
		time.Now().UTC().Format(time.RFC3339), cleanName, cleanEmail, service, req.Message,
	), nil
}

func sendEmail(ctx context.Context, req ContactRequest) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	workspaceEmail := os.Getenv("WORKSPACE_EMAIL") // e.g., "you@yourdomain.com"
	rawMessage, err := buildContactEmail(workspaceEmail, req)
	if err != nil {
		return err
	}

	return sendGmailRawMessage(ctx, workspaceEmail, rawMessage)
}

func sendSheetsFailureAlert(ctx context.Context, spreadsheetID, tabName string, req ContactRequest, sheetErr error) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	workspaceEmail := os.Getenv("WORKSPACE_EMAIL")
	rawMessage, err := buildSheetsFailureAlertEmail(workspaceEmail, spreadsheetID, tabName, req, sheetErr)
	if err != nil {
		return err
	}

	return sendGmailRawMessage(ctx, workspaceEmail, rawMessage)
}

func sendGmailRawMessage(ctx context.Context, workspaceEmail, rawMessage string) error {
	// Keyless Domain-Wide Delegation via Google's IAM Credentials API
	ts, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
		TargetPrincipal: os.Getenv("SERVICE_ACCOUNT_EMAIL"), // e.g., "website-backend@project-id.iam.gserviceaccount.com"
		Scopes:          []string{gmail.GmailSendScope},
		Subject:         workspaceEmail,
	})
	if err != nil {
		return fmt.Errorf("create impersonated token source: %w", err)
	}

	svc, err := gmail.NewService(ctx, option.WithHTTPClient(oauth2.NewClient(ctx, ts)))
	if err != nil {
		return fmt.Errorf("create gmail service: %w", err)
	}

	msg := &gmail.Message{
		Raw: base64.URLEncoding.EncodeToString([]byte(rawMessage)),
	}

	_, err = svc.Users.Messages.Send("me", msg).Context(ctx).Do()
	return err
}

func getClientIP(r *http.Request) string {
	// 1. Cloudflare's direct connecting client IP (most reliable behind Cloudflare)
	if ip := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); ip != "" {
		return ip
	}

	// 2. First IP in X-Forwarded-For chain
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		parts := strings.Split(xff, ",")
		if client := strings.TrimSpace(parts[0]); client != "" {
			return client
		}
	}

	// 3. Connection RemoteAddr (strip :port if present)
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}

	return "unknown"
}
