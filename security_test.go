package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestContactHandlerMethodHandling(t *testing.T) {
	for _, test := range []struct {
		method     string
		wantStatus int
	}{
		{method: http.MethodOptions, wantStatus: http.StatusNoContent},
		{method: http.MethodGet, wantStatus: http.StatusMethodNotAllowed},
	} {
		t.Run(test.method, func(t *testing.T) {
			r := httptest.NewRequest(test.method, "/contact", nil)
			r.RemoteAddr = "192.0.2.10:12345"
			w := httptest.NewRecorder()

			contactHandler(nil).ServeHTTP(w, r)
			if w.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, test.wantStatus)
			}
		})
	}
}

func TestValidateContactRequest(t *testing.T) {
	valid := ContactRequest{
		Name:           "Jane Doe",
		Email:          "jane@example.com",
		Service:        "Website development",
		Message:        "I would like to discuss a project.",
		TurnstileToken: "token",
	}
	if err := validateContactRequest(valid); err != nil {
		t.Fatalf("validateContactRequest() error = %v, want nil", err)
	}

	tests := []struct {
		name       string
		modify     func(r *ContactRequest)
		wantErrMsg string
	}{
		{
			name:       "empty name",
			modify:     func(r *ContactRequest) { r.Name = "   " },
			wantErrMsg: "Name is required",
		},
		{
			name:       "empty email",
			modify:     func(r *ContactRequest) { r.Email = "" },
			wantErrMsg: "Email address is required",
		},
		{
			name:       "invalid email",
			modify:     func(r *ContactRequest) { r.Email = "not-an-email" },
			wantErrMsg: "Please enter a valid email address",
		},
		{
			name:       "message too short",
			modify:     func(r *ContactRequest) { r.Message = "hi" },
			wantErrMsg: "Message must be at least 10 characters long",
		},
		{
			name:       "missing turnstile token",
			modify:     func(r *ContactRequest) { r.TurnstileToken = "" },
			wantErrMsg: "Security check required. Please complete the verification",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := valid
			tt.modify(&req)
			err := validateContactRequest(req)
			if err == nil {
				t.Fatalf("expected error for %s, got nil", tt.name)
			}
			if err.Error() != tt.wantErrMsg {
				t.Fatalf("error message = %q, want %q", err.Error(), tt.wantErrMsg)
			}
		})
	}
}

func TestBuildContactEmailSanitizesHeaders(t *testing.T) {
	req := ContactRequest{
		Name:           "Jane\r\nBcc: attacker@example.com",
		Email:          "jane@example.com",
		Service:        "Website\r\nDevelopment",
		Message:        "I would like to discuss a project.",
		TurnstileToken: "token",
	}

	message, err := buildContactEmail("sender@example.com", req)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(message, "\r\nBcc:") {
		t.Fatal("buildContactEmail() injected a header from user input")
	}
}

func TestRequireProxySecret(t *testing.T) {
	t.Setenv("PROXY_SECRET", "test-secret")

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	handler := requireProxySecret(next)

	for _, test := range []struct {
		name       string
		header     string
		wantStatus int
	}{
		{name: "missing secret", wantStatus: http.StatusForbidden},
		{name: "wrong secret", header: "wrong", wantStatus: http.StatusForbidden},
		{name: "correct secret", header: "test-secret", wantStatus: http.StatusAccepted},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/contact", nil)
			if test.header != "" {
				r.Header.Set("X-Proxy-Secret", test.header)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", w.Code, test.wantStatus)
			}
		})
	}
}

func TestRequireProxySecretRejectsRequestsWhenUnset(t *testing.T) {
	t.Setenv("PROXY_SECRET", "")
	handler := requireProxySecret(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("request should not reach the handler when PROXY_SECRET is unset")
	}))

	r := httptest.NewRequest(http.MethodPost, "/contact", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusInternalServerError)
	}
}

func TestValidateTurnstileHostnames(t *testing.T) {
	for _, hostnames := range []string{
		"example.com localhost",
		"127.0.0.1",
	} {
		if err := validateTurnstileHostnames(hostnames); err != nil {
			t.Errorf("validateTurnstileHostnames(%q) error = %v", hostnames, err)
		}
	}

	for _, hostnames := range []string{
		"",
		"example.com/path",
		"-invalid.example",
	} {
		if err := validateTurnstileHostnames(hostnames); err == nil {
			t.Errorf("validateTurnstileHostnames(%q) expected an error", hostnames)
		}
	}
}

func TestValidateEmailAddress(t *testing.T) {
	if _, err := validateEmailAddress("WORKSPACE_EMAIL", "sender@example.com"); err != nil {
		t.Fatalf("validateEmailAddress() error = %v", err)
	}
	for _, email := range []string{"", "not-an-email", "Sender <sender@example.com>"} {
		if _, err := validateEmailAddress("WORKSPACE_EMAIL", email); err == nil {
			t.Errorf("validateEmailAddress(%q) expected an error", email)
		}
	}
}

func TestContactHandlerRejectsOversizedBody(t *testing.T) {
	body := `{"name":"` + strings.Repeat("a", 70<<10) + `"}`
	r := httptest.NewRequest("POST", "/contact", strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:12345"
	w := httptest.NewRecorder()

	contactHandler(nil).ServeHTTP(w, r)
	if w.Code != 413 {
		t.Fatalf("status = %d, want 413", w.Code)
	}
}

func TestEmailRateLimiterAllow(t *testing.T) {
	limiter := newEmailRateLimiter(2, 10*time.Minute)

	// First two submissions from the same email should succeed
	if !limiter.Allow("user@example.com") {
		t.Fatal("first submission should be allowed")
	}
	// Case-insensitive test
	if !limiter.Allow("USER@example.com") {
		t.Fatal("second submission should be allowed")
	}
	// Third submission within 10 minutes should be rejected
	if limiter.Allow("user@example.com") {
		t.Fatal("third submission within 10 minutes should be rejected")
	}

	// Different email should still be allowed
	if !limiter.Allow("other@example.com") {
		t.Fatal("submission from different email should be allowed")
	}
}

func TestContactHandlerEnforcesEmailRateLimit(t *testing.T) {
	limiter := newEmailRateLimiter(2, 10*time.Minute)
	handler := contactHandler(limiter)

	payload := `{"name":"Jane Doe","email":"jane@example.com","service":"Web Dev","message":"Hello world test message!","turnstileToken":"dummy"}`

	// 1st request -> should pass rate limit (will fail later at Turnstile without mock, but Code != 429)
	r1 := httptest.NewRequest("POST", "/contact", strings.NewReader(payload))
	r1.RemoteAddr = "192.0.2.10:12345"
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code == http.StatusTooManyRequests {
		t.Fatalf("first request unexpectedly rate limited")
	}

	// 2nd request -> should pass rate limit
	r2 := httptest.NewRequest("POST", "/contact", strings.NewReader(payload))
	r2.RemoteAddr = "192.0.2.10:12345"
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code == http.StatusTooManyRequests {
		t.Fatalf("second request unexpectedly rate limited")
	}

	// 3rd request -> must be rejected with 429 Too Many Requests
	r3 := httptest.NewRequest("POST", "/contact", strings.NewReader(payload))
	r3.RemoteAddr = "192.0.2.10:12345"
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, r3)
	if w3.Code != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d, want %d", w3.Code, http.StatusTooManyRequests)
	}
}
