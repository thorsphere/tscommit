#!/usr/bin/env bash

# Required Notice: Copyright (c) 2026 thorsphere (https://thorsphere.com)
#
# SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
# Use is governed by the PolyForm Noncommercial License 1.0.0 that can be
# found in the LICENSE.md file. Any use not permitted by the license requires a separate license.

set -euo pipefail

# Require explicit deployment settings to avoid targeting the wrong service.
: "${PROJECT_ID:?Must set PROJECT_ID}"
: "${REGION:?Must set REGION}"
: "${SERVICE_NAME:?Must set SERVICE_NAME}"
: "${RUNTIME_SERVICE_ACCOUNT:?Must set RUNTIME_SERVICE_ACCOUNT}"
: "${CLOUD_RUN_ACCESS:?Must set CLOUD_RUN_ACCESS to public or private}"

# Default to the API for existing callers. Keep API secrets out of frontend deployments.
if (( $# > 1 )); then
  printf 'Usage: %s [srv|web]\n' "$0" >&2
  exit 1
fi
component="${1:-srv}"
case "$component" in
  srv)
    health_path=/commit/healthz
    runtime_flags=(--update-secrets 'API_TOKEN=tscommit_api_token:latest,OPENROUTER_API_KEY=tscommit_openrouter_api_key:latest')
    ;;
  web)
    : "${TSCOMMIT_SERVICE_URL:?Must set TSCOMMIT_SERVICE_URL to the API service URL}"
    : "${OIDC_ISSUER_URL:?Must set OIDC_ISSUER_URL to the Pocket ID issuer URL}"
    : "${OIDC_CLIENT_ID:?Must set OIDC_CLIENT_ID to the Pocket ID client ID}"
    : "${OIDC_REDIRECT_URL:?Must set OIDC_REDIRECT_URL to the frontend callback URL}"
    # Google's frontend can intercept the bare /healthz path on run.app.
    health_path=/web/healthz
    # Never mount OPENROUTER_API_KEY on the frontend; only API_TOKEN and OIDC secrets.
    runtime_flags=(
      --update-env-vars "TSCOMMIT_SERVICE_URL=$TSCOMMIT_SERVICE_URL,OIDC_ISSUER_URL=$OIDC_ISSUER_URL,OIDC_CLIENT_ID=$OIDC_CLIENT_ID,OIDC_REDIRECT_URL=$OIDC_REDIRECT_URL"
      --update-secrets 'API_TOKEN=tscommit_api_token:latest,OIDC_CLIENT_SECRET=tscommit_web_pocketid_client_secret:latest,OIDC_SESSION_SECRET=tscommit_web_pocketid_session_secret:latest'
    )
    ;;
  *)
    printf 'Usage: %s [srv|web]\n' "$0" >&2
    exit 1
    ;;
esac

# Require an explicit access mode; private also removes any public invoker grant.
case "$CLOUD_RUN_ACCESS" in
  public) access_flags=(--no-invoker-iam-check) ;;
  private) access_flags=(--invoker-iam-check --no-allow-unauthenticated) ;;
  *)
    printf 'Invalid CLOUD_RUN_ACCESS: expected public or private, got %s\n' "$CLOUD_RUN_ACCESS" >&2
    exit 1
    ;;
esac

# Use a same-named repository by default; the image name must match the service.
repository="${ARTIFACT_REPOSITORY:-$SERVICE_NAME}"
image_uri="${REGION}-docker.pkg.dev/${PROJECT_ID}/${repository}/${SERVICE_NAME}"

# Upload the Go module from the repository root, regardless of the working directory.
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"

printf 'Deploying %s in %s (%s), access: %s...\n' "$SERVICE_NAME" "$REGION" "$PROJECT_ID" "$CLOUD_RUN_ACCESS"

# Build the selected package and apply its runtime settings and access mode.
gcloud run deploy "$SERVICE_NAME" \
  --project "$PROJECT_ID" \
  --region "$REGION" \
  --source . \
  --set-build-env-vars "GOOGLE_BUILDABLE=./cmd/$component" \
  --service-account "$RUNTIME_SERVICE_ACCOUNT" \
  --timeout 300s \
  --image "$image_uri" \
  "${access_flags[@]}" \
  "${runtime_flags[@]}" \
  --quiet

# Resolve the URL for public probes and for the workflow's frontend deployment.
if [[ "$CLOUD_RUN_ACCESS" == public || ( "$component" == srv && -n "${GITHUB_OUTPUT:-}" ) ]]; then
  service_url=$(gcloud run services describe "$SERVICE_NAME" \
    --project "$PROJECT_ID" \
    --region "$REGION" \
    --format='value(status.url)')
  : "${service_url:?Deployment completed, but Cloud Run did not return a service URL}"
  if [[ "$service_url" == *$'\n'* || "$service_url" == *$'\r'* ]]; then
    printf 'Unexpected multiline service URL returned by Cloud Run.\n' >&2
    exit 1
  fi
fi

# Verify public access without a Google identity token or application token.
if [[ "$CLOUD_RUN_ACCESS" == public ]]; then
  health_url="${service_url%/}$health_path"

  # Retry transient errors, including IAM propagation, but require HTTP 200.
  if ! status=$(curl --disable --silent --show-error --fail --output /dev/null \
    --write-out '%{http_code}' --connect-timeout 5 --max-time 10 \
    --retry 4 --retry-all-errors --retry-delay 2 "$health_url") || [[ "$status" != 200 ]]; then
    printf 'Public health check failed for %s (HTTP %s); check Cloud Run access and ingress.\n' \
      "$health_url" "${status:-unavailable}" >&2
    exit 1
  fi
  printf 'Public health check passed: %s (HTTP 200)\n' "$health_url"
fi

# Pass the API URL to the frontend only after the API deploy and any probe succeed.
if [[ "$component" == srv && -n "${GITHUB_OUTPUT:-}" ]]; then
  printf 'service_url=%s\n' "$service_url" >> "$GITHUB_OUTPUT"
fi
