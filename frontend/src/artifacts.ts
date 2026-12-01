import { APIError, postAPI } from './api'
import type { components } from './api.generated'

const MAX_ARTIFACT_BYTES = 100 * 1024 * 1024

export async function downloadWorkloadArtifact(
  tenantId: string,
  runId: string,
  artifact: components['schemas']['WorkloadArtifact'],
): Promise<void> {
  const ticket = await postAPI<components['schemas']['WorkloadArtifactDownloadTicket']>(
    `/v1/tenants/${encodeURIComponent(tenantId)}/workload-runs/${encodeURIComponent(runId)}/artifacts/${encodeURIComponent(artifact.id)}/download-ticket`,
  )
  const expiresAt = Date.parse(ticket.expires_at)
  if (
    !ticket.download_url ||
    ticket.size_bytes < 0 ||
    ticket.size_bytes > MAX_ARTIFACT_BYTES ||
    !/^[a-f0-9]{64}$/.test(ticket.sha256) ||
    ticket.sha256 !== artifact.sha256 ||
    ticket.size_bytes !== artifact.size_bytes ||
    ticket.kind !== artifact.kind ||
    !Number.isFinite(expiresAt) ||
    expiresAt <= Date.now() ||
    expiresAt > Date.now() + 2 * 60 * 1000 + 30_000
  ) {
    throw new APIError(409, 'artifact_unavailable')
  }

  let endpoint: URL
  try {
    endpoint = new URL(ticket.download_url)
  } catch {
    throw new APIError(502, 'invalid_artifact_gateway')
  }
  if (
    endpoint.protocol !== 'https:' ||
    endpoint.username ||
    endpoint.password ||
    endpoint.search ||
    endpoint.hash ||
    endpoint.pathname !== `/v1/workload-artifacts/${encodeURIComponent(artifact.id)}`
  ) {
    throw new APIError(502, 'invalid_artifact_gateway')
  }

  let response: Response
  try {
    response = await fetch(endpoint, {
      method: 'GET',
      headers: { Authorization: `Bearer ${ticket.ticket}` },
      credentials: 'omit',
      redirect: 'error',
    })
  } catch {
    throw new APIError(502, 'artifact_gateway_unavailable')
  }
  if (!response.ok)
    throw new APIError(response.status >= 500 ? 502 : response.status, 'artifact_gateway_failed')
  if (
    response.headers.get('Content-Length') !== String(ticket.size_bytes) ||
    response.headers.get('X-Hako-Artifact-SHA256') !== ticket.sha256
  ) {
    throw new APIError(502, 'artifact_integrity_mismatch')
  }
  const bytes = new Uint8Array(await response.arrayBuffer())
  if (bytes.byteLength !== ticket.size_bytes) throw new APIError(502, 'artifact_integrity_mismatch')
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
  const actual = Array.from(digest, (byte) => byte.toString(16).padStart(2, '0')).join('')
  if (actual !== ticket.sha256) throw new APIError(502, 'artifact_integrity_mismatch')

  const objectURL = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }))
  try {
    const link = document.createElement('a')
    link.href = objectURL
    link.download = artifact.id
    link.click()
  } finally {
    window.setTimeout(() => URL.revokeObjectURL(objectURL), 0)
  }
}
