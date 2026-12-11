# Google Cloud & Google Workspace Setup Guide

This project sends contact emails through Gmail using **keyless Domain-Wide Delegation (DWD)**.

Instead of storing risky, long-lived service account JSON key files on disk, this application uses Google Cloud's **IAM Credentials API** to securely impersonate a service account authorized to send emails via Google Workspace.

---

## Architecture Overview

```
[ Local Dev (ADC) or Cloud Run ]
              │
              ▼ (IAM Service Account Token Creator)
[ Google Cloud Service Account ]
              │
              ▼ (Domain-Wide Delegation with gmail.send scope)
[ Google Workspace Mailbox (you@yourdomain.com) ]
              │
              ▼
       [ Gmail API Send ]
```

---

## Prerequisites

1. A **Google Cloud Project** with billing enabled.
2. A **Google Workspace Account** with Super Administrator access to [admin.google.com](https://admin.google.com).
3. Google Cloud CLI (`gcloud`) installed locally.

Follow the Google [docs](https://docs.cloud.google.com/sdk/docs/install-sdk) to install Google Cloud CLI---

## Step 1: Enable Required Google Cloud APIs

Run the following command to enable the necessary APIs in your Google Cloud project:

```bash
gcloud services enable \
  iamcredentials.googleapis.com \
  gmail.googleapis.com \
  sheets.googleapis.com \
  run.googleapis.com
```

- **`iamcredentials.googleapis.com`**: Allows keyless token minting via service account impersonation.
- **`gmail.googleapis.com`**: Required to send emails through Gmail.
- **`sheets.googleapis.com`**: Required for Google Sheets initialization/recording (see [google_sheets.md](google_sheets.md)).
- **`run.googleapis.com`**: Required to deploy and run the container on Cloud Run.

---

## Step 2: Create the Service Account

Create a dedicated service account for the website backend:

```bash
# Set your project ID
export PROJECT_ID=$(gcloud config get-value project)

# Create service account
gcloud iam service-accounts create website-backend \
  --description="Service account for website contact API" \
  --display-name="Website Backend"
```

The service account email will follow this format:

```
website-backend@${PROJECT_ID}.iam.gserviceaccount.com
```

### Retrieve the Service Account Client ID (Unique ID)

Google Workspace Domain-Wide Delegation requires the **numeric Client ID** (OAuth2 Unique ID), not the email address:

```bash
gcloud iam service-accounts describe \
  website-backend@${PROJECT_ID}.iam.gserviceaccount.com \
  --format="value(uniqueId)"
```

Save this numeric ID (e.g. `112233445566778899000`) for Step 4.

---

## Step 3: Grant IAM Impersonation Permissions

Because this project uses keyless impersonation, your developer account (locally) and the Cloud Run runtime service account (in production) must have the **Service Account Token Creator** role on the target service account.

### A. For Local Development (Your Google Account)

Grant yourself permission to impersonate the service account:

```bash
export DEVELOPER_EMAIL="you@example.com"

gcloud iam service-accounts add-iam-policy-binding \
  website-backend@${PROJECT_ID}.iam.gserviceaccount.com \
  --member="user:${DEVELOPER_EMAIL}" \
  --role="roles/iam.serviceAccountTokenCreator"
```

### B. For Cloud Run in Production

By default, Cloud Run runs as the default Compute Engine service account (`${PROJECT_NUMBER}-compute@developer.gserviceaccount.com`). Grant it permission to impersonate the service account:

```bash
export PROJECT_NUMBER=$(gcloud projects describe ${PROJECT_ID} --format="value(projectNumber)")

gcloud iam service-accounts add-iam-policy-binding \
  website-backend@${PROJECT_ID}.iam.gserviceaccount.com \
  --member="serviceAccount:${PROJECT_NUMBER}-compute@developer.gserviceaccount.com" \
  --role="roles/iam.serviceAccountTokenCreator"
```

_(Alternatively, attach the `website-backend` service account directly to Cloud Run at deploy time with `--service-account`. Grant this runtime service account the **Service Account Token Creator** role on the same `website-backend` target service account if it is configured to impersonate itself.)_

---

## Step 4: Configure Domain-Wide Delegation in Google Workspace

Authorize the service account to access your Google Workspace mailbox:

1. Open the [Google Workspace Admin Console](https://admin.google.com).
2. In the left navigation, go to **Security** → **Access and data control** → **API controls**.
3. Scroll down to the **Domain-wide delegation** section and click **Manage Domain Wide Delegation**.
4. Click **Add new**.
5. Fill in the fields:
   - **Client ID:** Paste the numeric `uniqueId` obtained in Step 2 (e.g. `112233445566778899000`).
   - **OAuth Scopes (comma-separated):**
     ```text
     https://www.googleapis.com/auth/gmail.send,https://www.googleapis.com/auth/drive.file
     ```
     *(If you only want Gmail delivery and not Google Sheets, omit `https://www.googleapis.com/auth/drive.file`. See [google_sheets.md](google_sheets.md) for why `drive.file` is used.)*
6. Click **Authorize**.

> [!NOTE]
> Changes to Domain-Wide Delegation can take 5–15 minutes to propagate across Google's infrastructure.

---

## Step 5: Test & Verify Locally

1. Authenticate with Google Cloud Application Default Credentials (ADC) using your developer account:

   ```bash
   gcloud auth application-default login
   ```

   *(If you are on WSL or a headless terminal where a browser cannot open automatically, add `--no-browser`. Note that `gcloud auth login` only signs in the CLI—the Go SDK requires **ADC** (`~/.config/gcloud/application_default_credentials.json`) locally so IAM Credentials API can verify your `roles/iam.serviceAccountTokenCreator` permission. On Cloud Run, the built-in metadata server supplies ADC automatically.)*

2. Set the required environment variables:

   ```bash
   export PORT=8080
   export PROXY_SECRET=local-test-secret
   export WORKSPACE_EMAIL=you@yourdomain.com
   export SERVICE_ACCOUNT_EMAIL=website-backend@${PROJECT_ID}.iam.gserviceaccount.com
   export TURNSTILE_SECRET_KEY="<your-local-development-secret-key>"
   export TURNSTILE_HOSTNAMES="localhost 127.0.0.1"
   ```

3. Run the application:
   ```bash
   go run .
   ```

At startup, the service executes `sanityCheck()`. If configuration and Google delegation are successful, you will see:

```json
{
  "time": "...",
  "severity": "INFO",
  "message": "Listening",
  "port": "8080",
  "cloud_run_service": "",
  "cloud_run_revision": ""
}
```

If impersonation or delegation fails, the server will log an error and exit immediately with a description of the issue.

---

## Step 6: Deploy to Cloud Run

Deploy the service to Cloud Run with recommended security settings:

```bash
gcloud run deploy my-contact-api \
  --source . \
  --region us-central1 \
  --allow-unauthenticated \
  --max-instances 3 \
  --concurrency 80 \
  --set-env-vars="WORKSPACE_EMAIL=you@yourdomain.com,SERVICE_ACCOUNT_EMAIL=website-backend@${PROJECT_ID}.iam.gserviceaccount.com,TURNSTILE_HOSTNAMES=yourdomain.com" \
  --set-secrets="PROXY_SECRET=PROXY_SECRET:latest,TURNSTILE_SECRET_KEY=TURNSTILE_SECRET_KEY:latest"
```

### Key Configuration Flags:

- **`--max-instances 3`**: Prevents auto-scaling bill shock during high-volume bot floods.
- **`--set-secrets`**: Pulls sensitive credentials securely from Google Secret Manager.

---

## Troubleshooting Common Errors

### `403 unauthorized_client: Client is unauthorized to retrieve access tokens using this method`

- **Cause:** Domain-Wide Delegation is not authorized or has not finished propagating.
- **Fix:** Verify in Google Workspace Admin (`admin.google.com`) that the numeric Client ID matches `gcloud iam service-accounts describe ... --format="value(uniqueId)"` and includes `https://www.googleapis.com/auth/gmail.send`. Allow up to 15 minutes after saving.

### `403 Permission 'iam.serviceAccounts.getAccessToken' denied on resource`

- **Cause:** The caller does not have permission to impersonate the service account.
- **Fix:** Ensure the account running the code (your user email locally, or the Cloud Run compute service account in production) has the `roles/iam.serviceAccountTokenCreator` role on `website-backend@...`.

### `400 invalid_grant`

- **Cause:** The `WORKSPACE_EMAIL` mailbox does not exist, is suspended, or is not in the same Google Workspace organization where Domain-Wide Delegation was configured.
- **Fix:** Ensure `WORKSPACE_EMAIL` matches an active Google Workspace user mailbox (e.g. `you@yourdomain.com`).
