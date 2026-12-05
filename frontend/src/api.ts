import { accessToken } from './auth'

export class APIError extends Error {
  constructor(
    readonly status: number,
    readonly code?: string,
  ) {
    super(`API request failed (${status})`)
  }
}

export function apiErrorMessage(error: unknown, resource: string): string {
  if (!(error instanceof APIError)) return `${resource}を取得できませんでした。`
  if (error.code === 'artifact_unavailable')
    return 'この成果物のブラウザー配信は有効でないか、現在ダウンロードできません。'
  if (error.code === 'artifact_integrity_mismatch')
    return '成果物の整合性を確認できなかったため、ダウンロードを中止しました。'
  switch (error.status) {
    case 403:
      return 'アクセス権限がありません。'
    case 404:
      return `${resource}が見つからないか、アクセスできません。`
    case 409:
      return '状態が更新されました。最新の情報を再読み込みしてください。'
    case 429:
      return 'リクエストが多すぎます。少し待ってから再読み込みしてください。'
    case 502:
      return resource === '成果物'
        ? '成果物の配信または整合性検証に失敗しました。時間をおいて再試行してください。'
        : 'サービスを一時的に利用できません。時間をおいて再読み込みしてください。'
    default:
      return error.status >= 500
        ? 'サービスを一時的に利用できません。時間をおいて再読み込みしてください。'
        : `${resource}を取得できませんでした。`
  }
}

export async function getAPI<T>(path: string, signal: AbortSignal): Promise<T> {
  return requestAPI<T>(path, signal, 'GET')
}

export async function postAPI<T>(
  path: string,
  body?: unknown,
  idempotencyKey?: string,
): Promise<T> {
  return requestAPI<T>(path, undefined, 'POST', body, idempotencyKey)
}

export async function updateAPI(
  path: string,
  method: 'PUT' | 'DELETE',
  body?: unknown,
): Promise<void> {
  await requestAPI(path, undefined, method, body)
}

async function requestAPI<T>(
  path: string,
  signal: AbortSignal | undefined,
  method: 'GET' | 'POST' | 'PUT' | 'DELETE',
  body?: unknown,
  idempotencyKey?: string,
): Promise<T> {
  const token = await accessToken()
  if (!token) throw new APIError(401)
  signal?.throwIfAborted()
  const headers: Record<string, string> = { Authorization: `Bearer ${token}` }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (idempotencyKey !== undefined) headers['Idempotency-Key'] = idempotencyKey
  const response = await fetch(path, {
    method,
    signal,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  if (!response.ok) {
    let code: string | undefined
    try {
      const responseBody: unknown = await response.json()
      if (typeof responseBody === 'object' && responseBody !== null && 'error' in responseBody) {
        const error = responseBody.error
        if (
          typeof error === 'object' &&
          error !== null &&
          'code' in error &&
          typeof error.code === 'string'
        )
          code = error.code
      }
    } catch {
      // Keep status-based handling when an intermediary returns an empty or non-JSON error.
    }
    throw new APIError(response.status, code)
  }
  if (response.status === 204) return undefined as T
  return response.json() as Promise<T>
}
