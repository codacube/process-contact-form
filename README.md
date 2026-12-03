# Contact Form Backend API

A Go HTTP service that receives website contact submissions, validates and verifies Cloudflare Turnstile tokens, applies an in-process email rate limit, and sends the message through Gmail using Google Workspace domain-wide delegation.

## Features

- `POST /contact` JSON endpoint
- Input length and email validation
- Cloudflare Turnstile action and hostname verification
- Shared `X-Proxy-Secret` header protection
- Two submissions per email address per 10-minute window
- Gmail API delivery with keyless service-account impersonation
- JSON structured logs

## Requirements

- Go 1.27 or newer
- A Google Cloud project
- A Google Workspace mailbox
- A Google Workspace domain-wide delegation setup
- A Cloudflare Turnstile widget

See [\_NOTES/Google.md](_NOTES/Google.md) for Google and Workspace setup and [\_NOTES/Cloudflare.md](_NOTES/Cloudflare.md) for Turnstile and proxy configuration.

## Configuration

| Variable                | Required | Description                                                                                      |
| ----------------------- | -------- | ------------------------------------------------------------------------------------------------ |
| `PORT`                  | No       | HTTP listen port. Defaults to `8080`.                                                            |
| `PROXY_SECRET`          | Yes      | Shared secret sent in `X-Proxy-Secret`. Required by every request.                               |
| `TURNSTILE_SECRET_KEY`  | Yes      | Cloudflare Turnstile secret key.                                                                 |
| `TURNSTILE_HOSTNAMES`   | Yes      | Space-separated hostnames accepted by Turnstile verification, for example `localhost 127.0.0.1`. |
| `WORKSPACE_EMAIL`       | Yes      | Google Workspace mailbox that sends and receives contact mail.                                   |
| `SERVICE_ACCOUNT_EMAIL` | Yes      | Service account authorized to impersonate `WORKSPACE_EMAIL`.                                     |

The service validates these values at startup and obtains a Gmail-send-scoped impersonation token. Startup fails if configuration or Google credentials are invalid.

Example local values:

```bash
export PORT=8080
export PROXY_SECRET="<sample-local-proxy-secret>"
export TURNSTILE_SECRET_KEY="<sample-turnstile-secret>"
export TURNSTILE_HOSTNAMES="localhost 127.0.0.1"
export WORKSPACE_EMAIL="contact@example.com"
export SERVICE_ACCOUNT_EMAIL="website-backend@sample-project.iam.gserviceaccount.com"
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

Authenticate Google Application Default Credentials:

```bash
gcloud auth application-default login
```

Set the environment variables shown above, then start the API:

```bash
go run .
```

The server listens on `http://localhost:8080` by default.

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

Run the repository checks, including race-enabled tests, `go vet`, and vulnerability scanning:

```bash
./check.sh
```

To run the checks and push in one step:

```bash
./check.sh && git push
```

To run the checks automatically before every push, install a local Git pre-push hook:

```bash
cat > .git/hooks/pre-push <<'EOF'
#!/usr/bin/env bash
set -e
./check.sh
EOF
chmod +x .git/hooks/pre-push
```

A rejected push means `check.sh` failed. Fix the reported issue and retry `git push`; the hook is bypassed only with `git push --no-verify`.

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
  --set-env-vars="TURNSTILE_HOSTNAMES=example.com,WORKSPACE_EMAIL=contact@example.com,SERVICE_ACCOUNT_EMAIL=website-backend@sample-project.iam.gserviceaccount.com" \
  --set-secrets="PROXY_SECRET=PROXY_SECRET:latest,TURNSTILE_SECRET_KEY=TURNSTILE_SECRET_KEY:latest"
```

The rate limiter is process-local and is not shared across Cloud Run instances. Use Cloudflare or another edge layer for distributed rate limiting in production.
