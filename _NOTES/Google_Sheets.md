# Google Sheets Integration Setup & Design

This document explains how Google Sheets integration is designed in this project, the three authorization options considered, why **`drive.file` with Domain-Wide Delegation (DWD)** was chosen, how to initialize the target spreadsheet locally, and how submissions and failures are handled at runtime.

---

## Architecture Overview

```text
[ Local Dev (ADC) or Cloud Run ]
              │
              ▼ (IAM Service Account Token Creator)
[ Google Cloud Service Account (SERVICE_ACCOUNT_EMAIL) ]
              │
              ▼ (Domain-Wide Delegation with drive.file scope)
[ Google Workspace User (WORKSPACE_EMAIL) ]
              │
              ▼
    [ Google Sheets API (sheets.googleapis.com) ]
     └─ Can access ONLY spreadsheets created by this app's Client ID
```

This follows the same keyless impersonation model described in [Google.md](Google.md): no JSON key files are stored on disk.

---

## Authorization Options Considered

### Option 1 (Chosen): Domain-Wide Delegation with `drive.file` scope

- **Scope:** `https://www.googleapis.com/auth/drive.file`
- **How it works:** The service account impersonates `WORKSPACE_EMAIL` via DWD and creates the spreadsheet using the Sheets API (`-init-sheet`). Because the sheet is created while impersonating `WORKSPACE_EMAIL`, the file lives inside your Google Workspace domain and is owned by `WORKSPACE_EMAIL`.
- **Pros:**
  - **No external Drive sharing required:** Works even when Google Workspace blocks sharing files outside your domain.
  - **File-level least privilege:** The `drive.file` scope only grants access to files **created or opened by this specific app (Client ID)** — it cannot list, read, or modify any other spreadsheets in `WORKSPACE_EMAIL`'s Drive.
  - **Normal internal sharing:** Because `WORKSPACE_EMAIL` owns the file inside your organization, you can share it with teammates inside your domain as usual.
- **Trade-offs:**
  - Cannot access an existing spreadsheet that was created manually in the browser; the sheet must be created via `-init-sheet` (and any existing rows copied over once).
  - Still uses DWD, so the Client ID is authorized at the Workspace Admin level (though tokens with `drive.file` remain scoped to app-created files).

### Option 2: Direct Sharing with the Service Account (No DWD for Sheets)

- **Scope:** `https://www.googleapis.com/auth/spreadsheets` (impersonating the service account without `Subject`)
- **How it works:** Share a single spreadsheet directly with `SERVICE_ACCOUNT_EMAIL` (`website-backend@<PROJECT_ID>.iam.gserviceaccount.com`) as **Editor**.
- **Pros:**
  - **Strictest identity isolation:** No DWD scope is added in Workspace Admin, and the service account has zero access to any Workspace mailbox or user Drive.
  - Works with pre-existing manually created sheets.
- **Why it was not chosen:**
  - Google Workspace treats `*.iam.gserviceaccount.com` as an **external domain**. When Workspace Drive policy blocks external sharing, attempting to share a sheet with the service account fails unless an admin loosens Drive sharing settings (such as allowlisting `iam.gserviceaccount.com` or configuring external sharing for a dedicated Shared Drive or Organizational Unit).

### Option 3: Domain-Wide Delegation with Broad `spreadsheets` Scope

- **Scope:** `https://www.googleapis.com/auth/spreadsheets` (impersonating `WORKSPACE_EMAIL` via DWD)
- **How it works:** Add the full `spreadsheets` scope to DWD and impersonate `WORKSPACE_EMAIL`.
- **Pros:**
  - Works with pre-existing manually created sheets without changing external Drive sharing policies.
- **Why it was not chosen:**
  - **Over-privileged:** Grants read/write access to **every spreadsheet** `WORKSPACE_EMAIL` owns or has access to, rather than isolating access to just the contact submissions sheet.

### Summary Comparison

| Criteria                                  | Option 1: DWD + `drive.file` (Chosen) | Option 2: Direct Share (`spreadsheets`) | Option 3: DWD + `spreadsheets`               |
| ----------------------------------------- | ------------------------------------- | --------------------------------------- | -------------------------------------------- |
| Works with external Drive sharing blocked | Yes                                   | No (requires Drive policy change)       | Yes                                          |
| Access limited to target sheet only       | Yes (app-created files only)          | Yes (explicitly shared files only)      | No (all sheets visible to `WORKSPACE_EMAIL`) |
| Requires Workspace Admin DWD update       | Yes (`drive.file`)                    | No                                      | Yes (`spreadsheets`)                         |
| Works with pre-existing manual sheet      | No (created via `-init-sheet`)        | Yes                                     | Yes                                          |

---

## Why `-init-sheet` Is a One-Time Bootstrap Step

Cloud Run instances are stateless and can scale across multiple containers (`--max-instances 3`). If the server automatically created a new spreadsheet whenever no ID was configured, container restarts or concurrent cold starts could create **multiple duplicate spreadsheets**.

Running `-init-sheet` once locally:

1. Creates a single spreadsheet owned by `WORKSPACE_EMAIL` (linked to the service account's Client ID under `drive.file`).
2. Configures the initial tab with frozen row 1 and bold column headers (`Timestamp`, `Name`, `Email`, `Service`, `Message`) using `ValueInputOption("RAW")`.
3. Prints the `GOOGLE_SHEETS_SPREADSHEET_ID` and spreadsheet URL so you can store the ID in your environment configuration and reuse that exact sheet across all Cloud Run instances.

---

## Setup Guide

### Step 1: Enable the Google Sheets API

```bash
gcloud services enable sheets.googleapis.com
```

_(You do not need to enable `drive.googleapis.com` for creating and writing sheets through `sheets.googleapis.com` with `drive.file`.)_

### Step 2: Add `drive.file` to Domain-Wide Delegation

1. Open the [Google Workspace Admin Console](https://admin.google.com).
2. Go to **Security** → **Access and data control** → **API controls** → **Manage Domain Wide Delegation**.
3. Edit the existing entry for your `website-backend` Client ID (configured in [Google.md](Google.md)).
4. Update the **OAuth Scopes** (comma-separated) to include `drive.file` alongside `gmail.send`:
   ```text
   https://www.googleapis.com/auth/gmail.send,https://www.googleapis.com/auth/drive.file
   ```
5. Click **Authorize** and allow 5–15 minutes for propagation.

### Step 3: Create the Spreadsheet Locally

Make sure your local Application Default Credentials (ADC) are active (needed locally for keyless impersonation; see [Google.md](Google.md#step-5-test--verify-locally) for `gcloud` installation and WSL notes) and export the two Google identity variables:

```bash
gcloud auth application-default login

export WORKSPACE_EMAIL=you@yourdomain.com
export SERVICE_ACCOUNT_EMAIL=${PROJECT_NAME}$@${PROJECT_ID}.iam.gserviceaccount.com
```

Run the initialization flag from the terminal:

```bash
go run . -init-sheet
```

Or run the **Init Google Sheet** launch configuration from VS Code's Run and Debug panel (using `.vscode/launch.json`, which writes any temporary debug binary into the gitignored `bin/` directory; use Go 1.27.5+ and keep Delve compatible with it via `go install github.com/go-delve/delve/cmd/dlv@latest`).

You can also customize the spreadsheet title or worksheet tab name:

```bash
go run . -init-sheet \
  -sheet-title "Baseline Digital Contact Submissions" \
  -sheet-tab "Submissions"
```

#### What `-init-sheet` creates

- **Title:** `Baseline Digital Contact Submissions` (or `-sheet-title`)
- **Tab:** `Submissions` (or `-sheet-tab`), with row 1 frozen (`FrozenRowCount: 1`)
- **Headers (`A1:E1`, bolded):** `Timestamp`, `Name`, `Email`, `Service`, `Message`
- **Output:** Prints the spreadsheet ID, browser URL, and `export GOOGLE_SHEETS_SPREADSHEET_ID=...` command.

Open the printed URL while signed in as `WORKSPACE_EMAIL` to verify the spreadsheet is in your Drive and share it internally with anyone else in your organization who needs to view submissions.

### Step 4: Configure Runtime Environment Variables

Set `GOOGLE_SHEETS_SPREADSHEET_ID` (and optionally `GOOGLE_SHEETS_TAB`, which defaults to `Submissions`) in your local environment / `.vscode/launch.json` and Cloud Run service:

```bash
export GOOGLE_SHEETS_SPREADSHEET_ID=<printed-spreadsheet-id>
# Optional (defaults to "Submissions"):
export GOOGLE_SHEETS_TAB=Submissions
```

---

## Runtime Behavior & Failure Notifications

When `POST /contact` succeeds in sending the contact email via Gmail:

1. If `GOOGLE_SHEETS_SPREADSHEET_ID` is set, [`recordContactToSheetBestEffort`](sheets.go) appends a row (`Timestamp` UTC RFC3339, `Name`, `Email`, `Service`, `Message`) to `<tab>!A:E` using `ValueInputOption("RAW")` (preventing spreadsheet formula injection) and `InsertDataOption("INSERT_ROWS")`.
2. **Non-blocking fallback:** If the spreadsheet is missing (`404`), inaccessible, or times out, the HTTP request still returns `200 {"sent": true}` because the contact email was already delivered.
3. **Logging & alert email:** The backend logs the full error as structured JSON (`severity: ERROR`) for Cloud Logging **and** sends a separate alert email (`[Contact API Alert] Failed to record submission to Google Sheets`) to `WORKSPACE_EMAIL` containing the spreadsheet ID, tab, error message, and submission details so you are notified immediately without having to inspect Cloud Run logs. Sending a separate alert email (with no `Reply-To` header) avoids accidentally leaking internal error details when replying to the visitor's contact email.

---

## Troubleshooting

- **`403 unauthorized_client`:** Domain-Wide Delegation is missing `https://www.googleapis.com/auth/drive.file` on the `website-backend` Client ID, or the change is still propagating (wait up to 15 minutes).
- **`403 Permission 'iam.serviceAccounts.getAccessToken' denied`:** Your local `gcloud auth application-default login` account lacks `roles/iam.serviceAccountTokenCreator` on `SERVICE_ACCOUNT_EMAIL` (see [Google.md](Google.md#step-3-grant-iam-impersonation-permissions)).
- **`403 Google Sheets API has not been used in project ... or it is disabled`:** Run `gcloud services enable sheets.googleapis.com`.
- **`google: could not find default credentials`:** Local ADC is missing (run `gcloud auth application-default login` in the same environment where you run/debug Go; add `--no-browser` if on WSL/headless).
- **`Delve is too old for version of Go`:** Update Delve for Go 1.27.5+ (`go install github.com/go-delve/delve/cmd/dlv@latest`) or run `go run . -init-sheet` directly in the terminal.
