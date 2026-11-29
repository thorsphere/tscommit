#!/usr/bin/env bash

# Copyright (c) 2026 thorsphere.
# All Rights Reserved. Use is governed by the Functional Source License v1.1
# (FSL-1.1-ALv2) that can be found in the LICENSE file.

set -euo pipefail

# Require explicit deployment settings to avoid targeting the wrong service.
: "${PROJECT_ID:?Must set PROJECT_ID}"
: "${REGION:?Must set REGION}"
: "${SERVICE_NAME:?Must set SERVICE_NAME}"
: "${RUNTIME_SERVICE_ACCOUNT:?Must set RUNTIME_SERVICE_ACCOUNT}"

# Use a same-named repository by default; the image name must match the service.
repository="${ARTIFACT_REPOSITORY:-$SERVICE_NAME}"
image_uri="${REGION}-docker.pkg.dev/${PROJECT_ID}/${repository}/${SERVICE_NAME}"

# Upload the Go module from the repository root, regardless of the working directory.
cd -- "$(dirname -- "${BASH_SOURCE[0]}")"

printf 'Deploying %s in %s (%s)...\n' "$SERVICE_NAME" "$REGION" "$PROJECT_ID"

# Build the server package and attach Secret Manager references without changing invoker IAM.
gcloud run deploy "$SERVICE_NAME" \
  --project "$PROJECT_ID" \
  --region "$REGION" \
  --source . \
  --set-build-env-vars 'GOOGLE_BUILDABLE=./cmd/srv' \
  --service-account "$RUNTIME_SERVICE_ACCOUNT" \
  --timeout 300s \
  --image "$image_uri" \
  --update-secrets 'API_TOKEN=tscommit_api_token:latest,OPENROUTER_API_KEY=tscommit_openrouter_api_key:latest' \
  --quiet

# Look up the canonical service URL without parsing human-readable output.
service_url=$(gcloud run services describe "$SERVICE_NAME" \
  --project "$PROJECT_ID" \
  --region "$REGION" \
  --format='value(status.url)')
: "${service_url:?Deployment completed, but Cloud Run did not return a service URL}"

printf 'Service URL: %s\nHealth endpoint: %s/commit/healthz\n' "$service_url" "$service_url"