#!/bin/sh
# Initialize local Docker settings, then pull and start the published image.
set -eu

usage() {
  printf '%s\n' 'Usage: ./scripts/docker-start.sh [--init-only]' \
    'Creates .env and config.docker.json only when missing.' \
    'Default: pull the configured image and wait for a healthy Compose service.' \
    '--init-only: generate local settings without requiring Docker.'
}

init_only=false
case "${1:-}" in
  '') ;;
  --init-only) init_only=true; shift ;;
  -h|--help) usage; exit 0 ;;
  *) usage >&2; exit 2 ;;
esac
if [ "$#" -ne 0 ]; then usage >&2; exit 2; fi

project_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$project_dir"

if [ ! -e .env ]; then
  key=$(LC_ALL=C od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  if [ "${#key}" -ne 64 ]; then
    printf '%s\n' 'Could not generate a gateway key from /dev/urandom.' >&2
    exit 1
  fi
  (
    umask 077
    set -C
    awk -v key="$key" '/^AGP_API_KEY=/ { print "AGP_API_KEY=" key; next } { print }' .env.example > .env
  )
  unset key
  printf '%s\n' 'Created .env with a random gateway API key (permissions 0600).'
else
  printf '%s\n' 'Keeping existing .env and gateway API key.'
fi

if [ ! -e config.docker.json ]; then
  (
    umask 022
    set -C
    cat config.docker.example.json > config.docker.json
  )
  printf '%s\n' 'Created config.docker.json with container-readable nonsecret defaults.'
else
  printf '%s\n' 'Keeping existing config.docker.json.'
fi

if [ "$init_only" = true ]; then
  printf '%s\n' 'Configuration initialized. Run docker compose up -d --wait to start.'
  exit 0
fi

if ! command -v docker >/dev/null 2>&1 || ! docker compose version >/dev/null 2>&1; then
  printf '%s\n' 'Install Docker Engine/Desktop with Docker Compose v2, then run this script again.' >&2
  exit 1
fi

docker compose config --quiet
docker compose pull
docker compose up -d --wait --wait-timeout 90
docker compose ps

printf '\n%s\n' \
  'Antigravity Protocol is running.' \
  'Default dashboard: http://127.0.0.1:8787' \
  'Default Responses API: http://127.0.0.1:8787/v1' \
  'Use AGP_API_KEY from .env in the dashboard and your agent client.' \
  'If you changed AGP_BIND_HOST or AGP_PORT, use that published address.' \
  'Add a Google account in the dashboard, or run:' \
  '  docker compose exec antigravity-protocol /antigravity-protocol login --no-browser --default' \
  'OAuth accounts and response state are kept in the antigravity-state volume.'
