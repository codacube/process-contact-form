# Cloudflare Configuration Guide

This guide details how to configure Cloudflare for this project, including **Turnstile bot protection (for both local development and production)**, **Edge WAF Rate Limiting**, and the **Shared Proxy Secret**.

---

## Architecture Overview

```
[ Visitor Browser ]
        │
        ▼ (Turnstile Widget solved on page)
[ Cloudflare Edge / Astro Frontend ]
        │ (Edge WAF Rate Limiting stops abuse here)
        ▼ (Server-to-Server fetch with X-Proxy-Secret)
[ Google Cloud Run (Go Backend) ]
        │ (Validates X-Proxy-Secret & sends email via Gmail API)
        ▼
   [ Gmail API ]
```

---

## 1. Cloudflare Turnstile Setup

Cloudflare Turnstile replaces traditional CAPTCHAs with privacy-preserving challenge verification.

### Option A: Dedicated Local Development Widget (In Cloudflare Dashboard)

Use a separate Cloudflare Turnstile widget and secret key for local development. This is distinct from the key used by the production Cloud Run runtime.

The development configuration should only be used for `localhost` / `127.0.0.1`; it must not be deployed to production.

1. Log in to the [Cloudflare Dashboard](https://dash.cloudflare.com).
2. In the left navigation, go to **Turnstile**.
3. Click **Add widget**:
   - **Widget name:** `Website Contact (Local Dev)`
   - **Domains:** Enter `localhost` and `127.0.0.1`.
   - **Widget Mode:** Select **Managed** (recommended) or **Non-interactive**.
4. Click **Create**.
5. Copy your **Site Key** and **Secret Key**.
6. Place the keys in your local environment:
   - **Frontend (`.env`):** `PUBLIC_TURNSTILE_SITE_KEY=<your-local-site-key>`
   - **Backend (`.vscode/launch.json` or shell):**
     ```bash
     export TURNSTILE_SECRET_KEY="<your-local-secret-key>"
     export TURNSTILE_HOSTNAMES="localhost 127.0.0.1"
     ```

> [!IMPORTANT]
> When rendering the Turnstile widget on your frontend, you **must** set `data-action="contact"`:
>
> ```html
> <div
>   class="cf-turnstile"
>   data-sitekey="YOUR_SITE_KEY"
>   data-action="contact"
> ></div>
> ```
>
> The Go backend verifies that the token was explicitly solved for the `contact` action to prevent cross-form token replay.

---

### Option B: Production Turnstile Widget

For your live website:

1. In the Cloudflare Dashboard, go to **Turnstile** → **Add widget**.
2. Fill in the details:
   - **Widget name:** `Website Contact (Production)`
   - **Domains:** Enter your production domain (e.g. `yourdomain.com`).
   - **Widget Mode:** **Managed**.
3. Click **Create**.
4. Copy the keys:
   - Store the **Site Key** in your frontend production environment variables (`PUBLIC_TURNSTILE_SITE_KEY`).
   - Store the **Secret Key** securely in Google Cloud Secret Manager (bound to `TURNSTILE_SECRET_KEY` on Cloud Run).

---

## 2. Cloudflare Edge WAF Rate Limiting (Primary Abuse Defense)

Because the Go backend runs serverless on Cloud Run (which autoscales and is stateless across instances), rate limiting is enforced at **Cloudflare's Edge** before traffic ever reaches Cloud Run.

### Configure Rate Limiting Rule:

1. In the Cloudflare Dashboard, select your domain.
2. Go to **Security** → **WAF** → **Rate Limiting Rules**.
3. Click **Create rule**:
   - **Rule name:** `Protect Contact Form Submissions`
   - **If incoming requests match:**
     - `URI Path` **equals** `/api/contact` (your public frontend API endpoint)
     - **AND** `Request Method` **equals** `POST`
   - **Rate limit criteria:**
     - **Requests:** `3` (or `5`) requests
     - **Period:** `10 minutes`
     - **Characteristics (Counting expression):** `IP`
   - **Action:**
     - Choose **Block** with response code **429 (Too Many Requests)**, or **Managed Challenge**.
     - **Duration:** `10 minutes`.
4. Click **Deploy**.

> [!TIP]
> This rule drops bot floods at Cloudflare's nearest edge data center. Your Cloud Run containers will never spin up for blocked requests, preventing compute costs, Google IAM quota depletion, and mailbox spamming.

---

## 3. Shared Proxy Secret (`X-Proxy-Secret`)

Cloud Run is protected from direct public scanning by requiring the `X-Proxy-Secret` HTTP header.

1. Generate a strong, cryptographically random secret string:
   ```bash
   openssl rand -hex 32
   ```
2. **On Cloud Run:** Store this value in Google Secret Manager and map it to the `PROXY_SECRET` environment variable.
3. **On Cloudflare (Astro SSR / Cloudflare Pages / Workers):**
   - Go to **Settings** → **Environment Variables** (or Secrets).
   - Add `PROXY_SECRET` with the generated secret string (do **not** prefix with `PUBLIC_`).
   - In your server-side API route (e.g. `src/pages/api/contact.ts`), inject this header into backend fetch calls:
     ```typescript
     const response = await fetch(`${BACKEND_URL}/contact`, {
       method: "POST",
       headers: {
         "Content-Type": "application/json",
         "X-Proxy-Secret": process.env.PROXY_SECRET,
       },
       body: JSON.stringify(payload),
     });
     ```

Any direct request to the Cloud Run `*.run.app` URL without this matching header will immediately return `403 Forbidden`.

---

## 4. SSL/TLS & Security Settings

For production deployments, apply these Cloudflare security baselines:

1. **SSL/TLS Encryption Mode:** Set to **Full (strict)** under **SSL/TLS** → **Overview**.
2. **Always Use HTTPS:** Enabled under **SSL/TLS** → **Edge Certificates**.
3. **Minimum TLS Version:** Set to **TLS 1.2** or **TLS 1.3**.
4. **Security Level:** Set to **Medium** under **Security** → **Settings**.

---

## Summary of Environment Variables

| Variable                    | Scope                   | Description                             | Environment-specific Value                   |
| :-------------------------- | :---------------------- | :-------------------------------------- | :------------------------------------------- |
| `PUBLIC_TURNSTILE_SITE_KEY` | Frontend (Public)       | Development or production Turnstile site key | Development key locally; production key for the live frontend |
| `TURNSTILE_SECRET_KEY`      | Backend & SSR (Private) | Matching Turnstile secret key                | Development key locally; runtime secret from Secret Manager in production |
| `TURNSTILE_HOSTNAMES`       | Backend (Private)       | Space-separated allowed domains              | `localhost 127.0.0.1` locally; production domain on Cloud Run |
| `PROXY_SECRET`              | Backend & SSR (Private) | Shared secret header (`X-Proxy-Secret`)       | Different development and production values may be used |
| `BACKEND_API_URL`           | Frontend SSR (Private)  | Cloud Run service endpoint                    | `https://my-api-xyz.run.app` |

Keep the development and runtime Turnstile credentials separate. The Go backend sends every token to Cloudflare's site-verification endpoint and requires `action: "contact"` plus an allowed hostname; it does not include a dummy-key bypass.
