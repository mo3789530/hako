#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
container_engine="${CONTAINER_ENGINE:-}"
if [[ -z "$container_engine" ]]; then
  if command -v podman >/dev/null 2>&1; then
    container_engine=podman
  elif command -v docker >/dev/null 2>&1; then
    container_engine=docker
  else
    echo "AWS Emulator tests require Docker or Podman" >&2
    exit 1
  fi
fi
if ! command -v "$container_engine" >/dev/null 2>&1; then
  echo "container engine not found: $container_engine" >&2
  exit 1
fi

version="${AWS_EMULATOR_VERSION:-1.0.823.1}"
port="${HAKO_AWS_EMULATOR_PORT:-9297}"
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ || ! "$port" =~ ^[0-9]{1,5}$ ]] || ((port < 1 || port > 65535)); then
  echo "invalid AWS Emulator version or port" >&2
  exit 1
fi
package_version="${version%.*}"
package_release="${version##*.}"

case "$(uname -m)" in
  x86_64|amd64) rpm_arch=x86_64 ;;
  aarch64|arm64) rpm_arch=aarch64 ;;
  *) echo "unsupported AWS Emulator host architecture: $(uname -m)" >&2; exit 1 ;;
esac

run_id="${BASHPID:-$$}-$RANDOM"
image="hako-aws-emulator:$run_id"
container="hako-aws-emulator-$run_id"
emulator_home="$(mktemp -d "${TMPDIR:-/tmp}/hako-aws-emulator.XXXXXX")"
if [[ "$container_engine" == podman ]] && command -v getenforce >/dev/null 2>&1 && [[ "$(getenforce)" == Enforcing ]]; then
  volume_suffix=:Z
else
  volume_suffix=
fi
user_namespace_args=()
if [[ "$container_engine" == podman ]]; then
  user_namespace_args=(--userns=keep-id)
fi

cleanup() {
	status=$?
	if ((status != 0)); then
	  "$container_engine" logs "$container" >&2 || true
	fi
  "$container_engine" rm --force "$container" >/dev/null 2>&1 || true
  "$container_engine" image rm "$image" >/dev/null 2>&1 || true
  rm -rf "$emulator_home"
}
trap cleanup EXIT

"$container_engine" build \
  --build-arg "AWS_EMULATOR_PACKAGE_VERSION=$package_version" \
  --build-arg "AWS_EMULATOR_PACKAGE_RELEASE=$package_release" \
  --build-arg "AWS_EMULATOR_RPM_ARCH=$rpm_arch" \
  --tag "$image" \
  --file "$repo_root/infra/test/aws-emulator/Dockerfile" \
  "$repo_root/infra/test/aws-emulator"

"$container_engine" run --detach \
  --name "$container" \
  --memory=2g --memory-swap=2g \
  "${user_namespace_args[@]}" \
  --publish "127.0.0.1:$port:$port" \
  --user "$(id -u):$(id -g)" \
  --env "HOME=$emulator_home" \
  --volume "$emulator_home:$emulator_home$volume_suffix" \
  "$image" -p "$port" >/dev/null

credentials_file="$emulator_home/.aws/emulator/$port/emulator_credentials"
ca_bundle="$emulator_home/.aws/emulator/$port/ca.pem"
for _ in $(seq 1 60); do
  if [[ -s "$credentials_file" && -s "$ca_bundle" ]] && curl --silent --fail \
    --cacert "$ca_bundle" "https://127.0.0.1:$port/__admin/health" >/dev/null; then
    break
  fi
  if ! "$container_engine" inspect "$container" >/dev/null 2>&1 || [[ "$($container_engine inspect --format '{{.State.Running}}' "$container" 2>/dev/null || true)" != true ]]; then
    break
  fi
  sleep 1
done
if [[ ! -s "$credentials_file" || ! -s "$ca_bundle" ]] || ! curl --silent --fail \
  --cacert "$ca_bundle" "https://127.0.0.1:$port/__admin/health" >/dev/null; then
  "$container_engine" logs "$container" >&2 || true
  echo "AWS Emulator did not become healthy on 127.0.0.1:$port" >&2
  exit 1
fi

cd "$repo_root"
env -u AWS_ACCESS_KEY_ID \
  -u AWS_SECRET_ACCESS_KEY \
  -u AWS_SESSION_TOKEN \
  -u AWS_PROFILE \
  -u AWS_DEFAULT_PROFILE \
  -u AWS_CONTAINER_CREDENTIALS_FULL_URI \
  -u AWS_CONTAINER_CREDENTIALS_RELATIVE_URI \
  -u AWS_ROLE_ARN \
  -u AWS_WEB_IDENTITY_TOKEN_FILE \
  AWS_SHARED_CREDENTIALS_FILE="$credentials_file" \
  AWS_CONFIG_FILE="$emulator_home/.aws/emulator/$port/config" \
  AWS_CA_BUNDLE="$ca_bundle" \
  AWS_EC2_METADATA_DISABLED=true \
  AWS_DISABLE_HOST_PREFIX_INJECTION=true \
  AWS_REGION=us-east-1 \
  AWS_DEFAULT_REGION=us-east-1 \
  HAKO_AWS_EMULATOR_ENDPOINT="https://127.0.0.1:$port" \
  go test -tags=awsemulator ./internal/awsemulator -count=1 -v
