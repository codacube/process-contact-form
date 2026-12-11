package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"google.golang.org/api/impersonate"
	"google.golang.org/api/option"
	"google.golang.org/api/sheets/v4"
)

const (
	defaultSpreadsheetTitle = "Baseline Digital Contact Submissions"
	defaultSheetTab         = "Submissions"
)

var contactSheetHeaders = []string{"Timestamp", "Name", "Email", "Service", "Message"}

func initSheet(ctx context.Context, title, tabName string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		title = defaultSpreadsheetTitle
	}
	tabName = strings.TrimSpace(tabName)
	if tabName == "" {
		tabName = defaultSheetTab
	}

	if strings.TrimSpace(os.Getenv("WORKSPACE_EMAIL")) == "" {
		return fmt.Errorf("WORKSPACE_EMAIL must be configured")
	}
	if strings.TrimSpace(os.Getenv("SERVICE_ACCOUNT_EMAIL")) == "" {
		return fmt.Errorf("SERVICE_ACCOUNT_EMAIL must be configured")
	}

	workspaceEmail, err := validateEmailAddress("WORKSPACE_EMAIL", os.Getenv("WORKSPACE_EMAIL"))
	if err != nil {
		return err
	}
	serviceAccountEmail, err := validateEmailAddress("SERVICE_ACCOUNT_EMAIL", os.Getenv("SERVICE_ACCOUNT_EMAIL"))
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	svc, err := newSheetsService(ctx, serviceAccountEmail, workspaceEmail)
	if err != nil {
		return err
	}

	created, err := createContactSheet(ctx, svc, title, tabName)
	if err != nil {
		return err
	}

	fmt.Printf("Created Google Sheet:\n")
	fmt.Printf("  Title:          %s\n", title)
	fmt.Printf("  Tab:            %s\n", tabName)
	fmt.Printf("  Spreadsheet ID: %s\n", created.SpreadsheetId)
	fmt.Printf("  URL:            %s\n\n", created.SpreadsheetUrl)
	fmt.Printf("Export this in your environment:\n")
	fmt.Printf("  export GOOGLE_SHEETS_SPREADSHEET_ID=%s\n", created.SpreadsheetId)
	return nil
}

func newSheetsService(ctx context.Context, serviceAccountEmail, workspaceEmail string) (*sheets.Service, error) {
	ts, err := impersonate.CredentialsTokenSource(ctx, impersonate.CredentialsConfig{
		TargetPrincipal: serviceAccountEmail,
		Scopes:          []string{sheets.DriveFileScope},
		Subject:         workspaceEmail,
	})
	if err != nil {
		return nil, fmt.Errorf("create Sheets impersonated token source: %w", err)
	}

	svc, err := sheets.NewService(ctx, option.WithHTTPClient(oauth2.NewClient(ctx, ts)))
	if err != nil {
		return nil, fmt.Errorf("create Sheets service: %w", err)
	}
	return svc, nil
}

func createContactSheet(ctx context.Context, svc *sheets.Service, title, tabName string) (*sheets.Spreadsheet, error) {
	created, err := svc.Spreadsheets.Create(&sheets.Spreadsheet{
		Properties: &sheets.SpreadsheetProperties{
			Title: title,
		},
		Sheets: []*sheets.Sheet{
			{
				Properties: &sheets.SheetProperties{
					Title: tabName,
					GridProperties: &sheets.GridProperties{
						FrozenRowCount: 1,
					},
				},
			},
		},
	}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("create spreadsheet: %w", err)
	}
	if created.SpreadsheetId == "" || len(created.Sheets) == 0 || created.Sheets[0].Properties == nil {
		return nil, fmt.Errorf("unexpected create spreadsheet response: missing spreadsheet or sheet metadata")
	}

	headerValues := make([]any, len(contactSheetHeaders))
	for i, h := range contactSheetHeaders {
		headerValues[i] = h
	}

	headerRange := formatSheetRange(tabName, fmt.Sprintf("A1:%c1", 'A'+len(contactSheetHeaders)-1))
	if _, err := svc.Spreadsheets.Values.Update(
		created.SpreadsheetId,
		headerRange,
		&sheets.ValueRange{Values: [][]any{headerValues}},
	).ValueInputOption("RAW").Context(ctx).Do(); err != nil {
		return nil, fmt.Errorf("write header row: %w", err)
	}

	sheetID := created.Sheets[0].Properties.SheetId
	if _, err := svc.Spreadsheets.BatchUpdate(created.SpreadsheetId, &sheets.BatchUpdateSpreadsheetRequest{
		Requests: []*sheets.Request{
			{
				RepeatCell: &sheets.RepeatCellRequest{
					Range: &sheets.GridRange{
						SheetId:          sheetID,
						StartRowIndex:    0,
						EndRowIndex:      1,
						StartColumnIndex: 0,
						EndColumnIndex:   int64(len(contactSheetHeaders)),
					},
					Cell: &sheets.CellData{
						UserEnteredFormat: &sheets.CellFormat{
							TextFormat: &sheets.TextFormat{
								Bold: true,
							},
						},
					},
					Fields: "userEnteredFormat.textFormat.bold",
				},
			},
		},
	}).Context(ctx).Do(); err != nil {
		return nil, fmt.Errorf("format header row: %w", err)
	}

	return created, nil
}

func formatSheetRange(tabName, cellRange string) string {
	escaped := strings.ReplaceAll(tabName, "'", "''")
	return fmt.Sprintf("'%s'!%s", escaped, cellRange)
}

func sheetsConfig() (spreadsheetID, tabName string) {
	spreadsheetID = strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_SPREADSHEET_ID"))
	tabName = strings.TrimSpace(os.Getenv("GOOGLE_SHEETS_TAB"))
	if tabName == "" {
		tabName = defaultSheetTab
	}
	return spreadsheetID, tabName
}

func buildContactSheetRow(now time.Time, req ContactRequest) ([]any, error) {
	cleanName, cleanEmail, service, err := sanitizeContactFields(req)
	if err != nil {
		return nil, err
	}

	return []any{
		now.UTC().Format(time.RFC3339),
		strings.TrimSpace(cleanName),
		cleanEmail,
		strings.TrimSpace(service),
		req.Message,
	}, nil
}

func appendContactRow(ctx context.Context, svc *sheets.Service, spreadsheetID, tabName string, row []any) error {
	appendRange := formatSheetRange(tabName, fmt.Sprintf("A:%c", 'A'+len(contactSheetHeaders)-1))
	_, err := svc.Spreadsheets.Values.Append(
		spreadsheetID,
		appendRange,
		&sheets.ValueRange{Values: [][]any{row}},
	).ValueInputOption("RAW").InsertDataOption("INSERT_ROWS").Context(ctx).Do()
	if err != nil {
		return fmt.Errorf("append row to spreadsheet: %w", err)
	}
	return nil
}

func recordContactToSheet(ctx context.Context, req ContactRequest, spreadsheetID, tabName string) error {
	workspaceEmail, err := validateEmailAddress("WORKSPACE_EMAIL", os.Getenv("WORKSPACE_EMAIL"))
	if err != nil {
		return err
	}
	serviceAccountEmail, err := validateEmailAddress("SERVICE_ACCOUNT_EMAIL", os.Getenv("SERVICE_ACCOUNT_EMAIL"))
	if err != nil {
		return err
	}

	row, err := buildContactSheetRow(time.Now(), req)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	svc, err := newSheetsService(ctx, serviceAccountEmail, workspaceEmail)
	if err != nil {
		return err
	}

	return appendContactRow(ctx, svc, spreadsheetID, tabName, row)
}

func recordContactToSheetBestEffort(ctx context.Context, req ContactRequest) {
	spreadsheetID, tabName := sheetsConfig()
	recordContactWithAlert(ctx, req, spreadsheetID, tabName, recordContactToSheet, sendSheetsFailureAlert)
}

func recordContactWithAlert(
	ctx context.Context,
	req ContactRequest,
	spreadsheetID, tabName string,
	appendFn func(context.Context, ContactRequest, string, string) error,
	alertFn func(context.Context, string, string, ContactRequest, error) error,
) {
	var err error
	if spreadsheetID == "" {
		err = fmt.Errorf("GOOGLE_SHEETS_SPREADSHEET_ID is not configured")
	} else {
		err = appendFn(ctx, req, spreadsheetID, tabName)
	}
	if err != nil {
		logger.Error("Failed to record contact submission to Google Sheet", "spreadsheet_id", spreadsheetID, "tab", tabName, "error", err)
		if alertErr := alertFn(ctx, spreadsheetID, tabName, req, err); alertErr != nil {
			logger.Error("Failed to send Google Sheets failure alert email", "spreadsheet_id", spreadsheetID, "tab", tabName, "error", alertErr)
		}
		return
	}

	logger.Info("Contact submission recorded to Google Sheet", "spreadsheet_id", spreadsheetID, "tab", tabName)
}
