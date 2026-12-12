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

# Build the server package, attach Secret Manager references, and apply the selected access mode.
gcloud run deploy "$SERVICE_NAME" \
  --project "$PROJECT_ID" \
  --region "$REGION" \
  --source . \
  --set-build-env-vars 'GOOGLE_BUILDABLE=./cmd/srv' \
  --service-account "$RUNTIME_SERVICE_ACCOUNT" \
  --timeout 300s \
  --image "$image_uri" \
  "${access_flags[@]}" \
  --update-secrets 'API_TOKEN=tscommit_api_token:latest,OPENROUTER_API_KEY=tscommit_openrouter_api_key:latest' \
  --quiet

# Verify public access without a Google identity token or application token.
if [[ "$CLOUD_RUN_ACCESS" == public ]]; then
  service_url=$(gcloud run services describe "$SERVICE_NAME" \
    --project "$PROJECT_ID" \
    --region "$REGION" \
    --format='value(status.url)')
  : "${service_url:?Deployment completed, but Cloud Run did not return a service URL}"
  health_url="${service_url%/}/commit/healthz"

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
