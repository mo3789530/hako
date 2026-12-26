#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

runtime="${HAKO_LOCAL_WORKSPACE_RUNTIME:-}"
if [[ -z "$runtime" ]]; then
  if [[ -n "${HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY:-}" && -n "${HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC:-}" ]]; then
    runtime="cloud-hypervisor"
  else
    runtime="podman"
  fi
fi
database_url="${HAKO_DATABASE_URL:-postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable}"
idp_addr="${HAKO_LOCAL_IDP_ADDR:-127.0.0.1:8787}"
issuer="${VITE_COGNITO_ISSUER:-http://${idp_addr}/pool}"
client_id="${VITE_COGNITO_CLIENT_ID:-hako-local-dev}"
api_addr="${HAKO_API_LISTEN_ADDR:-127.0.0.1:8080}"
plane_id="rp-local"
region="local"
capabilities="microvm"
image="${HAKO_DEFAULT_WORKSPACE_IMAGE:-}"
controller_dir="${HAKO_LOCAL_WORKSPACE_RUNTIME_DIR:-${TMPDIR:-/tmp}/hako-local-workspace-${UID}}"
journal_dir="${HAKO_LOCAL_WORKSPACE_JOURNAL_DIR:-$repo_root/build/local-workspace/journal}"

case "$runtime" in
  cloud-hypervisor)
    if [[ -z "${HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY:-}" || -z "${HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC:-}" ]]; then
      echo "cloud-hypervisor mode requires HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY and HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC" >&2
      exit 1
    fi
    if [[ ! -r /dev/kvm || ! -w /dev/kvm ]]; then
      echo "cloud-hypervisor mode requires readable and writable /dev/kvm" >&2
      exit 1
    fi
    if [[ -z "$image" ]]; then
      echo "cloud-hypervisor mode requires HAKO_DEFAULT_WORKSPACE_IMAGE" >&2
      exit 1
    fi
    ;;
  podman)
    plane_id="rp-local-podman"
    region="local-podman"
    capabilities="podman-container"
    image="${HAKO_LOCAL_PODMAN_IMAGE:-${image:-docker.io/library/alpine:3.22}}"
    ;;
  *)
    echo "HAKO_LOCAL_WORKSPACE_RUNTIME must be cloud-hypervisor or podman" >&2
    exit 1
    ;;
esac

controller_socket="${HAKO_LOCAL_WORKSPACE_CONTROLLER_SOCKET:-$controller_dir/controller.sock}"
ensure_private_directory() {
  local path="$1"
  mkdir -p -m 0700 "$path"
  local owner mode
  owner="$(stat -c %u -- "$path")"
  mode="$(stat -c %a -- "$path")"
  if [[ "$owner" != "$UID" ]] || (( (8#$mode & 0077) != 0 )); then
    echo "runtime directory must be owned by the current user and private: $path" >&2
    return 1
  fi
}
ensure_private_directory "$controller_dir"
ensure_private_directory "$journal_dir"
ensure_private_directory "$(dirname -- "$controller_socket")"

if [[ "$database_url" == "postgres://hako:local-dev-only@127.0.0.1:5432/hako?sslmode=disable" ]]; then
  postgres_container="${HAKO_LOCAL_POSTGRES_CONTAINER:-hako-dev-postgres}"
  if ! python3 - <<'PY' >/dev/null 2>&1
import socket

try:
    with socket.create_connection(("127.0.0.1", 5432), timeout=0.5):
        pass
except OSError:
    raise SystemExit(1)
PY
  then
    if ! command -v podman >/dev/null 2>&1 || ! podman container exists "$postgres_container"; then
      echo "local PostgreSQL is not listening on 127.0.0.1:5432 and container $postgres_container is unavailable" >&2
      exit 1
    fi
    podman start "$postgres_container" >/dev/null
    postgres_ready=false
    for _ in $(seq 1 100); do
      if podman exec "$postgres_container" pg_isready -U hako -d hako >/dev/null 2>&1; then
        postgres_ready=true
        break
      fi
      sleep 0.2
    done
    if [[ "$postgres_ready" != true ]]; then
      echo "local PostgreSQL container did not become ready: $postgres_container" >&2
      exit 1
    fi
  fi
fi

make build-local-workspace-stack
HAKO_DATABASE_URL="$database_url" make migrate
HAKO_DATABASE_URL="$database_url" HAKO_LOCAL_RESOURCE_PLANE_ID="$plane_id" \
  "$repo_root/build/hako-local-workspace-seed"

processes=()
cleanup() {
  local process_id
  for process_id in "${processes[@]}"; do
    kill "$process_id" 2>/dev/null || true
  done
  for process_id in "${processes[@]}"; do
    wait "$process_id" 2>/dev/null || true
  done
}
trap cleanup EXIT INT TERM

HAKO_LOCAL_IDP_ADDR="$idp_addr" \
HAKO_LOCAL_IDP_CLIENT_ID="$client_id" \
HAKO_LOCAL_IDP_SUBJECT=hako-local-user \
"$repo_root/build/hako-local-idp" &
processes+=("$!")

HAKO_DATABASE_URL="$database_url" \
HAKO_COGNITO_ISSUER="$issuer" \
HAKO_COGNITO_CLIENT_ID="$client_id" \
HAKO_API_LISTEN_ADDR="$api_addr" \
HAKO_API_HTTP_MODE=true \
HAKO_DEFAULT_RESOURCE_PLANE_REGION="$region" \
HAKO_DEFAULT_WORKSPACE_IMAGE="$image" \
HAKO_DEFAULT_WORKSPACE_CAPABILITIES="$capabilities" \
HAKO_LOCAL_WORKSPACE_RUNTIME="$runtime" \
"$repo_root/build/hako-api" &
processes+=("$!")

HAKO_LOCAL_WORKSPACE_RUNTIME="$runtime" \
HAKO_LOCAL_WORKSPACE_JOURNAL_DIR="$journal_dir" \
HAKO_LOCAL_WORKSPACE_CONTROLLER_SOCKET="$controller_socket" \
HAKO_LOCAL_RESOURCE_PLANE_ID="$plane_id" \
HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY="${HAKO_LOCAL_CLOUD_HYPERVISOR_BINARY:-}" \
HAKO_LOCAL_CLOUD_HYPERVISOR_STATE_DIR="${HAKO_LOCAL_CLOUD_HYPERVISOR_STATE_DIR:-$repo_root/build/local-workspace/cloud-hypervisor}" \
HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC="${HAKO_LOCAL_CLOUD_HYPERVISOR_LAUNCH_SPEC:-}" \
HAKO_LOCAL_WORKSPACE_GATEWAY_ORIGIN="${HAKO_LOCAL_WORKSPACE_GATEWAY_ORIGIN:-https://localhost:8443}" \
HAKO_LOCAL_PODMAN_BINARY="${HAKO_LOCAL_PODMAN_BINARY:-}" \
HAKO_LOCAL_PODMAN_IMAGE="$image" \
HAKO_LOCAL_PODMAN_COMMAND_JSON="${HAKO_LOCAL_PODMAN_COMMAND_JSON:-}" \
HAKO_LOCAL_PODMAN_STATE_DIR="${HAKO_LOCAL_PODMAN_STATE_DIR:-$repo_root/build/local-workspace/podman-workspaces}" \
"$repo_root/build/hako-local-workspace-reconciler" &
processes+=("$!")

for _ in $(seq 1 100); do
  if [[ -S "$controller_socket" ]]; then
    break
  fi
  sleep 0.2
done
if [[ ! -S "$controller_socket" ]]; then
  echo "local Workspace Controller did not create $controller_socket" >&2
  exit 1
fi

HAKO_DATABASE_URL="$database_url" \
HAKO_LOCAL_WORKSPACE_CONTROLLER_SOCKET="$controller_socket" \
HAKO_LOCAL_RESOURCE_PLANE_ID="$plane_id" \
"$repo_root/build/hako-local-workspace-worker" &
processes+=("$!")

wait_for_http() {
  local url="$1"
  local label="$2"
  local process_id
  for _ in $(seq 1 100); do
    if python3 - "$url" <<'PY' >/dev/null 2>&1
import sys
import urllib.request

try:
    urllib.request.urlopen(sys.argv[1], timeout=0.5).close()
except Exception:
    raise SystemExit(1)
PY
    then
      return
    fi
    for process_id in "${processes[@]}"; do
      if ! kill -0 "$process_id" 2>/dev/null; then
        echo "$label stopped during startup" >&2
        return 1
      fi
    done
    sleep 0.2
  done
  echo "timed out waiting for $label at $url" >&2
  return 1
}

wait_for_http "http://$idp_addr/pool/.well-known/openid-configuration" "local identity provider"
wait_for_http "http://$api_addr/healthz" "Hako API"

echo "Hako local Workspace runtime: $runtime ($plane_id)"
echo "Hako API: http://$api_addr"
echo "Local identity provider: http://$idp_addr"
echo "Web Console: http://127.0.0.1:5173"

cd frontend
HAKO_DEV_API_TARGET="${HAKO_DEV_API_TARGET:-http://$api_addr}" \
VITE_COGNITO_ISSUER="$issuer" \
VITE_COGNITO_CLIENT_ID="$client_id" \
VITE_HAKO_LOCAL_AUTO_LOGIN=true \
bun run dev
