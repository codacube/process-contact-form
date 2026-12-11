# Contact Form Backend API

A Go HTTP service that receives website contact submissions, validates and verifies Cloudflare Turnstile tokens, applies an in-process email rate limit, and sends the message through Gmail using Google Workspace domain-wide delegation.

## Features

- `POST /contact` JSON endpoint
- Input length and email validation
- Cloudflare Turnstile action and hostname verification
- Shared `X-Proxy-Secret` header protection
- Two submissions per email address per 10-minute window
- Gmail API delivery with keyless service-account impersonation
- Google Sheets submission recording (best-effort after email delivery, with alert email on failure)
- One-time `-init-sheet` CLI bootstrap to create a Google Sheet with contact headers
- JSON structured logs

## Requirements

- Go 1.27.5 or newer (if debugging in VS Code, use a Delve version compatible with Go 1.27+, e.g. `go install github.com/go-delve/delve/cmd/dlv@latest`)
- Google Cloud CLI (`gcloud`) for local Application Default Credentials (ADC)
- A Google Cloud project
- A Google Workspace mailbox
- A Google Workspace domain-wide delegation setup
- A Cloudflare Turnstile widget

See [\_NOTES/Google.md](_NOTES/Google.md) for Google and Workspace setup, [\_NOTES/Google_Sheets.md](_NOTES/Google_Sheets.md) for Google Sheets bootstrap and authorization design, and [\_NOTES/Cloudflare.md](_NOTES/Cloudflare.md) for Turnstile and proxy configuration.

## Configuration

| Variable                       | Required | Description                                                                                                |
| ------------------------------ | -------- | ---------------------------------------------------------------------------------------------------------- |
| `PORT`                         | No       | HTTP listen port. Defaults to `8080`.                                                                      |
| `PROXY_SECRET`                 | Yes      | Shared secret sent in `X-Proxy-Secret`. Required by every request.                                         |
| `TURNSTILE_SECRET_KEY`         | Yes      | Cloudflare Turnstile secret key.                                                                           |
| `TURNSTILE_HOSTNAMES`          | Yes      | Space-separated hostnames accepted by Turnstile verification, for example `localhost 127.0.0.1`.           |
| `WORKSPACE_EMAIL`              | Yes      | Google Workspace mailbox that sends and receives contact mail.                                             |
| `SERVICE_ACCOUNT_EMAIL`        | Yes      | Service account authorized to impersonate `WORKSPACE_EMAIL`.                                               |
| `GOOGLE_SHEETS_SPREADSHEET_ID` | No       | Target Google Sheet ID (printed by `-init-sheet`). If unset or unreachable, email delivery still succeeds. |
| `GOOGLE_SHEETS_TAB`            | No       | Worksheet tab name in the target spreadsheet. Defaults to `Submissions`.                                   |

The service validates these values at startup and obtains a Gmail-send-scoped impersonation token. Startup fails if configuration or Google credentials are invalid.

Example local values:

```bash
export PORT=8080
export PROXY_SECRET="<sample-local-proxy-secret>"
export TURNSTILE_SECRET_KEY="<sample-turnstile-secret>"
export TURNSTILE_HOSTNAMES="localhost 127.0.0.1"
export WORKSPACE_EMAIL="contact@example.com"
export SERVICE_ACCOUNT_EMAIL="website-backend@sample-project.iam.gserviceaccount.com"
export GOOGLE_SHEETS_SPREADSHEET_ID="<google-sheet-id>"
export GOOGLE_SHEETS_TAB="<google-sheet-tab-name>"
```

Do not commit real credentials or use these examples as production secrets.

## API

### `POST /contact`

Request body:

```json
{
  "name": "Jane Doe",
  "email": "jane@example.com",
  "service": "Website development",
  "message": "I would like to discuss a new website project.",
  "turnstileToken": "<fresh-turnstile-token>"
}
```

Required headers:

```text
Content-Type: application/json
X-Proxy-Secret: <matching-proxy-secret>
```

Successful response:

```json
{
  "sent": true
}
```

The handler also accepts `OPTIONS /contact` and returns `204 No Content`. Other methods return `405 Method Not Allowed`.

Common errors:

| Status | Meaning                                          |
| ------ | ------------------------------------------------ |
| `400`  | Invalid JSON, contact fields, or Turnstile token |
| `403`  | Missing or incorrect proxy secret                |
| `413`  | Request body exceeds 64 KiB                      |
| `429`  | Email rate limit exceeded                        |
| `500`  | Gmail delivery failed                            |
| `503`  | Turnstile verification unavailable               |

## Run locally

Authenticate Google Application Default Credentials (required locally for keyless service-account impersonation via IAM Credentials API; on Cloud Run, the metadata server provides ADC automatically):

```bash
gcloud auth application-default login
```

_(If `gcloud` is not installed yet or you are on Ubuntu/WSL without auto-browser launch, see [\_NOTES/Google.md](_NOTES/Google.md#step-5-test--verify-locally).)_

### Option A: Run from terminal

Set the environment variables shown above, then start the API:

```bash
go run .
```

The server listens on `http://localhost:8080` by default.

To build the executable into a local `bin/` directory and run it:

```bash
mkdir -p bin
go build -o bin/contact-api .
./bin/contact-api
```

The same executable can initialize the Google Sheet:

```bash
./bin/contact-api -init-sheet
```

To initialize the Google Sheet with header columns once (requires only `WORKSPACE_EMAIL` and `SERVICE_ACCOUNT_EMAIL`, plus `sheets.googleapis.com` and the `drive.file` DWD scope — see [\_NOTES/Google_Sheets.md](_NOTES/Google_Sheets.md)):

```bash
go run . -init-sheet
```

Optional flags: `-sheet-title` (default `"Baseline Digital Contact Submissions"`) and `-sheet-tab` (default `"Submissions"`).

### Option B: Run/debug in VS Code

1. Install the [Go extension for VS Code](https://marketplace.visualstudio.com/items?itemName=golang.Go) and a compatible Delve debugger:

   ```bash
   go install github.com/go-delve/delve/cmd/dlv@latest
   ```

   Make sure the directory containing `dlv` (usually `$(go env GOPATH)/bin`) is on `PATH` when VS Code starts.

2. Create `.vscode/launch.json` in the workspace and add the launch configurations below. Replace the example values with your local settings. The **Run Contact API** profile starts the server; **Init Google Sheet** runs the one-time `-init-sheet` command.

   ```json
   {
     "version": "0.2.0",
     "configurations": [
       {
         "name": "Run Contact API",
         "type": "go",
         "request": "launch",
         "mode": "debug",
         "program": "${workspaceFolder}",
         "output": "${workspaceFolder}/bin/__debug_bin_api",
         "env": {
           "PORT": "8080",
           "PROXY_SECRET": "local-test-secret",
           "TURNSTILE_SECRET_KEY": "<your-local-turnstile-secret>",
           "TURNSTILE_HOSTNAMES": "localhost 127.0.0.1",
           "WORKSPACE_EMAIL": "you@example.com",
           "SERVICE_ACCOUNT_EMAIL": "your-service-account@your-project.iam.gserviceaccount.com",
           "GOOGLE_SHEETS_SPREADSHEET_ID": "<google-sheet-id>",
           "GOOGLE_SHEETS_TAB": "<eg. Sheet1>"
         }
       },
       {
         "name": "Init Google Sheet",
         "type": "go",
         "request": "launch",
         "mode": "debug",
         "program": "${workspaceFolder}",
         "output": "${workspaceFolder}/bin/__debug_bin_init_sheet",
         "args": ["-init-sheet"],
         "env": {
           "WORKSPACE_EMAIL": "you@example.com",
           "SERVICE_ACCOUNT_EMAIL": "your-service-account@your-project.iam.gserviceaccount.com"
         }
       }
     ]
   }
   ```

   `PROXY_SECRET` can be any local test value; send the same value in the `X-Proxy-Secret` header when testing requests. Use a local Turnstile secret and matching local widget configuration; see [\_NOTES/Cloudflare.md](_NOTES/Cloudflare.md). Google API calls also require local ADC (`gcloud auth application-default login`) and the Google/Workspace setup described in [\_NOTES/Google.md](_NOTES/Google.md).

   To record submissions in Sheets while debugging, add `GOOGLE_SHEETS_SPREADSHEET_ID` (and optionally `GOOGLE_SHEETS_TAB`) to the **Run Contact API** profile's `env`. The sheet initialization profile needs the Sheets API and `drive.file` delegation scope; see [\_NOTES/Google_Sheets.md](_NOTES/Google_Sheets.md).

3. Open **Run and Debug** in VS Code, choose a profile, and press **F5**. The API profile listens on `http://localhost:8080` by default. The `output` paths keep temporary Delve binaries under the gitignored `bin/` directory.

`.vscode/` is gitignored because launch configurations may contain local credentials. Keep real secrets in your local file only; do not commit them.

Test invalid request handling:

```bash
curl -i http://localhost:8080/contact \
  -H "X-Proxy-Secret: <sample-local-proxy-secret>" \
  -H "Content-Type: application/json" \
  --data '{}'
```

Test a submission with a fresh Turnstile token:

```bash
curl -i http://localhost:8080/contact \
  -H "X-Proxy-Secret: <sample-local-proxy-secret>" \
  -H "Content-Type: application/json" \
  --data '{
    "name": "Jane Doe",
    "email": "jane@example.com",
    "service": "Website development",
    "message": "I would like to discuss a new website project.",
    "turnstileToken": "<fresh-turnstile-token>"
  }'
```

Turnstile tokens are single-use and expire shortly after issuance.

## Tests

Run the unit tests:

```bash
go test ./...
```

Run the repository checks, including tests, `go vet`, and vulnerability scanning:

```bash
./check.sh
```

To run `./check.sh` automatically on every `git push`, install a local Git `pre-push` hook (note that `.git/hooks/` is not tracked by Git, so this must be set up per clone):

```bash
cat <<'EOF' > .git/hooks/pre-push
#!/usr/bin/env bash
set -euo pipefail
./check.sh
EOF
chmod +x .git/hooks/pre-push
```

If any check fails, `git push` is aborted (use `git push --no-verify` to bypass in an emergency).

## Cloud Run deployment

1. Store `PROXY_SECRET` and `TURNSTILE_SECRET_KEY` in Google Secret Manager.
2. Deploy with the remaining environment variables.
3. Attach an identity with permission to impersonate `SERVICE_ACCOUNT_EMAIL`.
4. Add Cloudflare or another trusted proxy in front of the service.
5. Configure Cloudflare to send the matching `X-Proxy-Secret` header.

Example deployment variables:

```bash
gcloud run deploy contact-api \
  --source . \
  --region us-central1 \
  --allow-unauthenticated \
  --max-instances 3 \
  --set-env-vars="TURNSTILE_HOSTNAMES=example.com,WORKSPACE_EMAIL=contact@example.com,SERVICE_ACCOUNT_EMAIL=website-backend@sample-project.iam.gserviceaccount.com,GOOGLE_SHEETS_SPREADSHEET_ID=<spreadsheet-id>" \
  --set-secrets="PROXY_SECRET=PROXY_SECRET:latest,TURNSTILE_SECRET_KEY=TURNSTILE_SECRET_KEY:latest"
```

The rate limiter is process-local and is not shared across Cloud Run instances. Use Cloudflare or another edge layer for distributed rate limiting in production.
