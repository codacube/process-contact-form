package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

func TestFormatSheetRange(t *testing.T) {
	if got, want := formatSheetRange("Submissions", "A1:E1"), "'Submissions'!A1:E1"; got != want {
		t.Fatalf("formatSheetRange() = %q, want %q", got, want)
	}
	if got, want := formatSheetRange("Team's Leads", "A1:E1"), "'Team''s Leads'!A1:E1"; got != want {
		t.Fatalf("formatSheetRange() = %q, want %q", got, want)
	}
}

func TestInitSheetRequiresEnvVars(t *testing.T) {
	t.Setenv("WORKSPACE_EMAIL", "")
	t.Setenv("SERVICE_ACCOUNT_EMAIL", "website-backend@example.iam.gserviceaccount.com")
	if err := initSheet(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "WORKSPACE_EMAIL") {
		t.Fatalf("expected WORKSPACE_EMAIL error, got %v", err)
	}

	t.Setenv("WORKSPACE_EMAIL", "contact@example.com")
	t.Setenv("SERVICE_ACCOUNT_EMAIL", "")
	if err := initSheet(context.Background(), "", ""); err == nil || !strings.Contains(err.Error(), "SERVICE_ACCOUNT_EMAIL") {
		t.Fatalf("expected SERVICE_ACCOUNT_EMAIL error, got %v", err)
	}
}

func TestCreateContactSheet(t *testing.T) {
	var (
		createReq sheets.Spreadsheet
		updateReq sheets.ValueRange
		batchReq  sheets.BatchUpdateSpreadsheetRequest
		gotUpdate bool
		gotBatch  bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v4/spreadsheets":
			if err := json.NewDecoder(r.Body).Decode(&createReq); err != nil {
				t.Fatalf("decode create request: %v", err)
			}
			_ = json.NewEncoder(w).Encode(sheets.Spreadsheet{
				SpreadsheetId:  "sheet-123",
				SpreadsheetUrl: "https://docs.google.com/spreadsheets/d/sheet-123/edit",
				Sheets: []*sheets.Sheet{
					{Properties: &sheets.SheetProperties{SheetId: 42, Title: "Submissions"}},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/v4/spreadsheets/sheet-123/values/'Submissions'!A1:E1":
			if got := r.URL.Query().Get("valueInputOption"); got != "RAW" {
				t.Fatalf("valueInputOption = %q, want RAW", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&updateReq); err != nil {
				t.Fatalf("decode update request: %v", err)
			}
			gotUpdate = true
			_ = json.NewEncoder(w).Encode(sheets.UpdateValuesResponse{})
		case r.Method == http.MethodPost && r.URL.Path == "/v4/spreadsheets/sheet-123:batchUpdate":
			if err := json.NewDecoder(r.Body).Decode(&batchReq); err != nil {
				t.Fatalf("decode batchUpdate request: %v", err)
			}
			gotBatch = true
			_ = json.NewEncoder(w).Encode(sheets.BatchUpdateSpreadsheetResponse{})
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	}))
	defer srv.Close()

	svc, err := sheets.NewService(
		context.Background(),
		option.WithHTTPClient(srv.Client()),
		option.WithEndpoint(srv.URL),
	)
	if err != nil {
		t.Fatalf("sheets.NewService() error = %v", err)
	}

	created, err := createContactSheet(context.Background(), svc, "My Submissions", "Submissions")
	if err != nil {
		t.Fatalf("createContactSheet() error = %v", err)
	}
	if created.SpreadsheetId != "sheet-123" {
		t.Fatalf("SpreadsheetId = %q, want sheet-123", created.SpreadsheetId)
	}
	if createReq.Properties == nil || createReq.Properties.Title != "My Submissions" {
		t.Fatalf("unexpected create title: %+v", createReq.Properties)
	}
	if len(createReq.Sheets) != 1 || createReq.Sheets[0].Properties.GridProperties.FrozenRowCount != 1 {
		t.Fatalf("expected 1 sheet with FrozenRowCount=1, got %+v", createReq.Sheets)
	}
	if !gotUpdate || len(updateReq.Values) != 1 || len(updateReq.Values[0]) != len(contactSheetHeaders) {
		t.Fatalf("unexpected header update: gotUpdate=%v values=%+v", gotUpdate, updateReq.Values)
	}
	for i, want := range contactSheetHeaders {
		if updateReq.Values[0][i] != want {
			t.Fatalf("header[%d] = %v, want %q", i, updateReq.Values[0][i], want)
		}
	}
	if !gotBatch || len(batchReq.Requests) != 1 || batchReq.Requests[0].RepeatCell == nil {
		t.Fatalf("expected bold header batchUpdate, got %+v", batchReq.Requests)
	}
	if batchReq.Requests[0].RepeatCell.Range.SheetId != 42 {
		t.Fatalf("batchUpdate SheetId = %d, want 42", batchReq.Requests[0].RepeatCell.Range.SheetId)
	}
}

func TestSheetsConfig(t *testing.T) {
	t.Setenv("GOOGLE_SHEETS_SPREADSHEET_ID", "  sheet-abc  ")
	t.Setenv("GOOGLE_SHEETS_TAB", "")

	id, tab := sheetsConfig()
	if id != "sheet-abc" || tab != defaultSheetTab {
		t.Fatalf("sheetsConfig() = (%q, %q), want (%q, %q)", id, tab, "sheet-abc", defaultSheetTab)
	}

	t.Setenv("GOOGLE_SHEETS_TAB", "  Leads  ")
	_, tab = sheetsConfig()
	if tab != "Leads" {
		t.Fatalf("sheetsConfig() tab = %q, want %q", tab, "Leads")
	}
}

func TestBuildContactSheetRow(t *testing.T) {
	ts := time.Date(2026, 12, 10, 1, 2, 3, 0, time.UTC)
	req := ContactRequest{
		Name:           "Jane\r\nDoe",
		Email:          "Jane Doe <jane@example.com>",
		Service:        "   ",
		Message:        "=1+1 formula text",
		TurnstileToken: "token",
	}

	row, err := buildContactSheetRow(ts, req)
	if err != nil {
		t.Fatalf("buildContactSheetRow() error = %v", err)
	}
	if len(row) != 5 {
		t.Fatalf("len(row) = %d, want 5", len(row))
	}
	if row[0] != "2026-12-10T01:02:03Z" {
		t.Fatalf("row[0] = %v, want 2026-12-10T01:02:03Z", row[0])
	}
	if row[1] != "JaneDoe" {
		t.Fatalf("row[1] = %v, want JaneDoe", row[1])
	}
	if row[2] != "jane@example.com" {
		t.Fatalf("row[2] = %v, want jane@example.com", row[2])
	}
	if row[3] != "General Inquiry" {
		t.Fatalf("row[3] = %v, want General Inquiry", row[3])
	}
	if row[4] != "=1+1 formula text" {
		t.Fatalf("row[4] = %v, want =1+1 formula text", row[4])
	}
}

func TestAppendContactRow(t *testing.T) {
	var (
		appendReq sheets.ValueRange
		gotAppend bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v4/spreadsheets/sheet-123/values/'Submissions'!A:E:append" {
			if got := r.URL.Query().Get("valueInputOption"); got != "RAW" {
				t.Fatalf("valueInputOption = %q, want RAW", got)
			}
			if got := r.URL.Query().Get("insertDataOption"); got != "INSERT_ROWS" {
				t.Fatalf("insertDataOption = %q, want INSERT_ROWS", got)
			}
			if err := json.NewDecoder(r.Body).Decode(&appendReq); err != nil {
				t.Fatalf("decode append request: %v", err)
			}
			gotAppend = true
			_ = json.NewEncoder(w).Encode(sheets.AppendValuesResponse{})
			return
		}
		t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
	}))
	defer srv.Close()

	svc, err := sheets.NewService(
		context.Background(),
		option.WithHTTPClient(srv.Client()),
		option.WithEndpoint(srv.URL),
	)
	if err != nil {
		t.Fatalf("sheets.NewService() error = %v", err)
	}

	row := []any{"2026-12-10T01:02:03Z", "Jane Doe", "jane@example.com", "Web Dev", "Hello world test!"}
	if err := appendContactRow(context.Background(), svc, "sheet-123", "Submissions", row); err != nil {
		t.Fatalf("appendContactRow() error = %v", err)
	}
	if !gotAppend || len(appendReq.Values) != 1 || len(appendReq.Values[0]) != 5 {
		t.Fatalf("unexpected append payload: gotAppend=%v values=%+v", gotAppend, appendReq.Values)
	}
}

func TestBuildSheetsFailureAlertEmail(t *testing.T) {
	req := ContactRequest{
		Name:           "Jane Doe",
		Email:          "jane@example.com",
		Service:        "Web Dev",
		Message:        "Hello world test message!",
		TurnstileToken: "token",
	}

	raw, err := buildSheetsFailureAlertEmail("support@example.com", "sheet-404", "Submissions", req, errors.New("404 not found"))
	if err != nil {
		t.Fatalf("buildSheetsFailureAlertEmail() error = %v", err)
	}
	if strings.Contains(raw, "Reply-To:") {
		t.Fatal("alert email must not set Reply-To to visitor email")
	}
	for _, want := range []string{
		"To: support@example.com",
		"Spreadsheet ID: sheet-404",
		"Tab: Submissions",
		"Error: 404 not found",
		"Name: Jane Doe",
		"Email: jane@example.com",
		"Hello world test message!",
	} {
		if !strings.Contains(raw, want) {
			t.Fatalf("alert email missing %q:\n%s", want, raw)
		}
	}
}

func TestRecordContactWithAlert(t *testing.T) {
	req := ContactRequest{
		Name:           "Jane Doe",
		Email:          "jane@example.com",
		Service:        "Web Dev",
		Message:        "Hello world test message!",
		TurnstileToken: "token",
	}

	t.Run("no alert on success", func(t *testing.T) {
		alertCalled := false
		recordContactWithAlert(
			context.Background(),
			req,
			"sheet-123",
			"Submissions",
			func(context.Context, ContactRequest, string, string) error { return nil },
			func(context.Context, string, string, ContactRequest, error) error {
				alertCalled = true
				return nil
			},
		)
		if alertCalled {
			t.Fatal("alertFn should not be called when sheet append succeeds")
		}
	})

	t.Run("sends alert when sheet fails", func(t *testing.T) {
		var gotErr error
		alertCalled := false
		wantErr := errors.New("Requested entity was not found")

		recordContactWithAlert(
			context.Background(),
			req,
			"sheet-missing",
			"Submissions",
			func(context.Context, ContactRequest, string, string) error { return wantErr },
			func(_ context.Context, spreadsheetID, tabName string, _ ContactRequest, err error) error {
				alertCalled = true
				gotErr = err
				if spreadsheetID != "sheet-missing" || tabName != "Submissions" {
					t.Fatalf("unexpected alert target: %q / %q", spreadsheetID, tabName)
				}
				return errors.New("alert send also failed")
			},
		)
		if !alertCalled || !errors.Is(gotErr, wantErr) {
			t.Fatalf("expected alertCalled=true with wantErr, got called=%v err=%v", alertCalled, gotErr)
		}
	})

	t.Run("sends alert when spreadsheet ID is missing", func(t *testing.T) {
		appendCalled := false
		alertCalled := false

		recordContactWithAlert(
			context.Background(),
			req,
			"",
			"Submissions",
			func(context.Context, ContactRequest, string, string) error {
				appendCalled = true
				return nil
			},
			func(_ context.Context, spreadsheetID, tabName string, _ ContactRequest, err error) error {
				alertCalled = true
				if spreadsheetID != "" || tabName != "Submissions" {
					t.Fatalf("unexpected alert target: %q / %q", spreadsheetID, tabName)
				}
				if err == nil || !strings.Contains(err.Error(), "GOOGLE_SHEETS_SPREADSHEET_ID is not configured") {
					t.Fatalf("unexpected alert error: %v", err)
				}
				return nil
			},
		)

		if appendCalled {
			t.Fatal("appendFn should not be called when spreadsheet ID is missing")
		}
		if !alertCalled {
			t.Fatal("alertFn should be called when spreadsheet ID is missing")
		}
	})
}
