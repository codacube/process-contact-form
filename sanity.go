package main

import (
	"context"
	"fmt"
	"net"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/impersonate"
)

func sanityCheck() error {
	if os.Getenv("K_SERVICE") != "" && strings.TrimSpace(os.Getenv("PROXY_SECRET")) == "" {
		return fmt.Errorf("PROXY_SECRET must be configured on Cloud Run")
	}

	required := []string{
		"TURNSTILE_SECRET_KEY",
		"TURNSTILE_HOSTNAMES",
		"WORKSPACE_EMAIL",
		"SERVICE_ACCOUNT_EMAIL",
	}
	for _, name := range required {
		if strings.TrimSpace(os.Getenv(name)) == "" {
			return fmt.Errorf("%s must be configured", name)
		}
	}

	if port := os.Getenv("PORT"); port != "" {
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return fmt.Errorf("PORT must be an integer from 1 to 65535")
		}
	}

	if err := validateTurnstileHostnames(os.Getenv("TURNSTILE_HOSTNAMES")); err != nil {
		return err
	}

	workspaceEmail, err := validateEmailAddress("WORKSPACE_EMAIL", os.Getenv("WORKSPACE_EMAIL"))
	if err != nil {
		return err
	}
	serviceAccountEmail, err := validateEmailAddress("SERVICE_ACCOUNT_EMAIL", os.Getenv("SERVICE_ACCOUNT_EMAIL"))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tokenSource, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
		TargetPrincipal: serviceAccountEmail,
		Scopes:          []string{gmail.GmailSendScope},
		Subject:         workspaceEmail,
	})
	if err != nil {
		return fmt.Errorf("configure Google service-account impersonation: %w", err)
	}
	if _, err := tokenSource.Token(); err != nil {
		return fmt.Errorf("verify Google credentials and Gmail delegation: %w", err)
	}

	if strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_SPREADSHEET_ID")) == "" {
		logger.Warn("GOOGLE_SHEETS_SPREADSHEET_ID is not configured; contact submissions will not be recorded to Google Sheets")
	}

	return nil
}

func validateTurnstileHostnames(value string) error {
	for _, hostname := range strings.Fields(value) {
		if net.ParseIP(hostname) != nil {
			continue
		}
		if len(hostname) == 0 || len(hostname) > 253 {
			return fmt.Errorf("TURNSTILE_HOSTNAMES contains an invalid hostname")
		}
		for _, label := range strings.Split(hostname, ".") {
			if len(label) == 0 || len(label) > 63 ||
				label[0] == '-' || label[len(label)-1] == '-' {
				return fmt.Errorf("TURNSTILE_HOSTNAMES contains an invalid hostname")
			}
			for _, char := range label {
				if !(char >= 'a' && char <= 'z' ||
					char >= 'A' && char <= 'Z' ||
					char >= '0' && char <= '9' ||
					char == '-') {
					return fmt.Errorf("TURNSTILE_HOSTNAMES contains an invalid hostname")
				}
			}
		}
	}
	if len(strings.Fields(value)) == 0 {
		return fmt.Errorf("TURNSTILE_HOSTNAMES must contain at least one hostname")
	}
	return nil
}

func validateEmailAddress(name, value string) (string, error) {
	address, err := mail.ParseAddress(value)
	if err != nil || address.Address != strings.TrimSpace(value) {
		return "", fmt.Errorf("%s must be a valid email address", name)
	}
	return address.Address, nil
}
