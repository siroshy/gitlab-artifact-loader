#!/bin/sh
set -eu

CDPATH= cd -- "$(dirname -- "$0")"
CGO_ENABLED=1 GOOS=linux go build -tags migrated_fynedo -o gitlab-artifact-loader .
