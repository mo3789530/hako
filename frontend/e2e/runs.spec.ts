import { expect, test } from '@playwright/test'

test('shows agent runs in the list, board and detail', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  let cancellationRequested = false
  let cancellationCalls = 0
  await page.route('**/v1/tenants/tenant-1/workload-runs**', async (route) => {
    expect(route.request().headers().authorization).toBe('Bearer test-token')
    const run = {
      id: 'run-1',
      kind: 'agent',
      state: 'running',
      subprocess_type: 'direct',
      github_repository_id: 42,
      updated_at: '2026-11-29T00:00:00Z',
      artifacts: [
        {
          id: 'artifact-1',
          kind: 'logs',
          size_bytes: 15,
          sha256: '328c11d19dd3367443614e8a49747e653ac777daacf640dec9cbfe9413b2ee2c',
        },
      ],
    }
    if (route.request().method() === 'POST') {
      cancellationCalls++
      cancellationRequested = true
      return route.fulfill({ status: 202, json: { ...run, desired_state: 'cancelled' } })
    }
    const body = route.request().url().includes('/run-1')
      ? { ...run, ...(cancellationRequested ? { desired_state: 'cancelled' } : {}) }
      : { items: [run], total: 1, limit: 20, offset: 0 }
    await route.fulfill({ json: body })
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs/run-1/subprocess', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-1',
        workload_run_id: 'run-1',
        available: true,
        subprocess: { type: 'speckit', version: '1' },
        state: 'waiting_approval',
        current_step: 'review_spec',
        revision: 3,
        approval: { id: 'approval-1', revision: 3, summary: 'Review the specification' },
        updated_at: '2026-11-29T00:00:00Z',
      },
    }),
  )
  await page.route(
    '**/v1/tenants/tenant-1/workload-runs/run-1/artifacts/artifact-1/download-ticket',
    (route) =>
      route.fulfill({
        status: 201,
        json: {
          ticket: 'one-artifact-ticket',
          expires_at: new Date(Date.now() + 60_000).toISOString(),
          size_bytes: 15,
          sha256: '328c11d19dd3367443614e8a49747e653ac777daacf640dec9cbfe9413b2ee2c',
          kind: 'logs',
          download_url: 'https://artifacts.rp-1.example.test/v1/workload-artifacts/artifact-1',
        },
      }),
  )
  await page.route(
    'https://artifacts.rp-1.example.test/v1/workload-artifacts/artifact-1',
    (route) => {
      if (route.request().method() === 'OPTIONS')
        return route.fulfill({
          status: 204,
          headers: {
            'Access-Control-Allow-Origin': 'http://127.0.0.1:4173',
            'Access-Control-Allow-Methods': 'GET, OPTIONS',
            'Access-Control-Allow-Headers': 'Authorization',
            'Access-Control-Max-Age': '300',
          },
        })
      expect(route.request().headers().authorization).toBe('Bearer one-artifact-ticket')
      expect(route.request().method()).toBe('GET')
      return route.fulfill({
        status: 200,
        body: 'sample artifact',
        headers: {
          'Access-Control-Allow-Origin': 'http://127.0.0.1:4173',
          'Access-Control-Expose-Headers':
            'Content-Length, Content-Disposition, X-Hako-Artifact-SHA256',
          'Content-Length': '15',
          'X-Hako-Artifact-SHA256':
            '328c11d19dd3367443614e8a49747e653ac777daacf640dec9cbfe9413b2ee2c',
        },
      })
    },
  )
  await page.goto('/tenants/tenant-1/runs')
  await expect(page.getByRole('link', { name: 'run-1' })).toBeVisible()
  await page.getByRole('button', { name: 'Kanban表示' }).click()
  await expect(page.getByRole('heading', { name: '実行中' })).toBeVisible()
  await expect(page.getByText('Repository ID 42')).toBeVisible()
  await page.getByRole('link', { name: 'run-1' }).click()
  await expect(page.getByRole('heading', { name: 'run-1' })).toBeVisible()
  await expect(page.getByText('状態 running')).toBeVisible()
  await expect(page.getByText('工程 review_spec')).toBeVisible()
  await expect(page.getByText('承認待ち: Review the specification (revision 3)')).toBeVisible()
  await expect(
    page.getByText(
      'logs — 15 bytes — SHA-256 328c11d19dd3367443614e8a49747e653ac777daacf640dec9cbfe9413b2ee2c',
    ),
  ).toBeVisible()
  const artifactDownload = page.waitForEvent('download')
  await page.getByRole('button', { name: 'ダウンロード' }).click()
  expect((await artifactDownload).suggestedFilename()).toBe('artifact-1')
  await expect(page.getByText('成果物を検証してダウンロードしました。')).toBeVisible()
  await page.getByRole('button', { name: 'Runをキャンセル' }).click()
  await expect(page.getByText('キャンセルを受け付けました。状態を確認しています。')).toBeVisible()
  await expect(page.getByRole('button', { name: 'Runをキャンセル' })).toHaveCount(0)
  expect(cancellationCalls).toBe(1)
})

test('refuses a workload artifact whose downloaded bytes do not match the advertised digest', async ({
  page,
}) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  const digest = '328c11d19dd3367443614e8a49747e653ac777daacf640dec9cbfe9413b2ee2c'
  await page.route('**/v1/tenants/tenant-digest/workload-runs/run-digest', (route) =>
    route.fulfill({
      json: {
        id: 'run-digest',
        kind: 'agent',
        state: 'succeeded',
        subprocess_type: 'direct',
        updated_at: '2026-11-29T00:00:00Z',
        artifacts: [{ id: 'artifact-digest', kind: 'logs', size_bytes: 15, sha256: digest }],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-digest/workload-runs/run-digest/subprocess', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-digest',
        workload_run_id: 'run-digest',
        available: false,
        subprocess: { type: 'direct', version: '1' },
        state: 'unavailable',
      },
    }),
  )
  await page.route('**/artifacts/artifact-digest/download-ticket', (route) =>
    route.fulfill({
      status: 201,
      json: {
        ticket: 'digest-ticket',
        expires_at: new Date(Date.now() + 60_000).toISOString(),
        size_bytes: 15,
        sha256: digest,
        kind: 'logs',
        download_url: 'https://artifacts.rp-1.example.test/v1/workload-artifacts/artifact-digest',
      },
    }),
  )
  await page.route(
    'https://artifacts.rp-1.example.test/v1/workload-artifacts/artifact-digest',
    (route) => {
      if (route.request().method() === 'OPTIONS')
        return route.fulfill({
          status: 204,
          headers: {
            'Access-Control-Allow-Origin': 'http://127.0.0.1:4173',
            'Access-Control-Allow-Methods': 'GET, OPTIONS',
            'Access-Control-Allow-Headers': 'Authorization',
          },
        })
      return route.fulfill({
        status: 200,
        body: 'corrupt artifact',
        headers: {
          'Access-Control-Allow-Origin': 'http://127.0.0.1:4173',
          'Access-Control-Expose-Headers': 'Content-Length, X-Hako-Artifact-SHA256',
          'Content-Length': '15',
          'X-Hako-Artifact-SHA256': digest,
        },
      })
    },
  )
  let downloaded = false
  page.on('download', () => {
    downloaded = true
  })
  await page.goto('/tenants/tenant-digest/runs/run-digest')
  await page.getByRole('button', { name: 'ダウンロード' }).click()
  await expect(page.getByRole('alert')).toHaveText(
    '成果物の整合性を確認できなかったため、ダウンロードを中止しました。',
  )
  expect(downloaded).toBe(false)
})

test('shows access denied and does not expose cached data after logout', async ({ page }) => {
  await page.addInitScript(() => {
    if (sessionStorage.getItem('test-seeded')) return
    sessionStorage.setItem('test-seeded', 'yes')
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-denied/workload-runs**', (route) =>
    route.fulfill({ status: 403 }),
  )
  await page.route('https://issuer.example.test/.well-known/openid-configuration', (route) =>
    route.fulfill({
      json: {
        issuer: 'https://issuer.example.test',
        authorization_endpoint: 'https://login.example.test/oauth2/authorize',
      },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  let logoutURL = ''
  await page.route('https://login.example.test/logout**', (route) => {
    logoutURL = route.request().url()
    return route.fulfill({ status: 302, headers: { Location: 'http://127.0.0.1:4173/' } })
  })
  await page.goto('/tenants/tenant-denied/runs')
  await expect(page.getByText('アクセス権限がありません。')).toBeVisible()
  await page.getByRole('button', { name: 'ログアウト' }).click()
  await expect(page).toHaveURL('/')
  expect(new URL(logoutURL).searchParams.get('client_id')).toBe('test-client')
  expect(new URL(logoutURL).searchParams.get('logout_uri')).toBe('http://127.0.0.1:4173/')
  await expect
    .poll(() =>
      page.evaluate(() =>
        sessionStorage.getItem('oidc.user:https://issuer.example.test:test-client'),
      ),
    )
    .toBeNull()
})

test('explains hidden not-found runs and can retry the detail request', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  let attempts = 0
  await page.route('**/v1/tenants/tenant-1/workload-runs/run-hidden', (route) => {
    attempts++
    if (attempts === 1)
      return route.fulfill({
        status: 404,
        json: { error: { code: 'not_found', message: 'private detail' } },
      })
    return route.fulfill({
      json: {
        id: 'run-hidden',
        kind: 'agent',
        state: 'succeeded',
        updated_at: '2026-11-29T00:00:00Z',
      },
    })
  })
  await page.goto('/tenants/tenant-1/runs/run-hidden')
  await expect(page.getByRole('alert')).toHaveText('Runが見つからないか、アクセスできません。')
  await page.getByRole('button', { name: '再読み込み' }).click()
  await expect(page.getByRole('heading', { name: 'run-hidden' })).toBeVisible()
  expect(attempts).toBe(2)
  await expect(page.getByText('private detail')).toHaveCount(0)
})

test('shows a safe retry message for a conflicting run revision', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs/run-conflict', (route) =>
    route.fulfill({
      status: 409,
      json: { error: { code: 'revision_conflict', message: 'private detail' } },
    }),
  )
  await page.goto('/tenants/tenant-1/runs/run-conflict')
  await expect(page.getByRole('alert')).toHaveText(
    '状態が更新されました。最新の情報を再読み込みしてください。',
  )
  await expect(page.getByText('private detail')).toHaveCount(0)
})

test('reports a stale cancellation request without exposing API details', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs/run-stale-cancel**', (route) => {
    if (route.request().method() === 'POST')
      return route.fulfill({
        status: 409,
        json: { error: { code: 'state_conflict', message: 'private detail' } },
      })
    return route.fulfill({
      json: {
        id: 'run-stale-cancel',
        kind: 'agent',
        state: 'running',
        updated_at: '2026-11-29T00:00:00Z',
      },
    })
  })
  await page.goto('/tenants/tenant-1/runs/run-stale-cancel')
  await page.getByRole('button', { name: 'Runをキャンセル' }).click()
  await expect(page.getByRole('alert')).toHaveText(
    '状態が更新されました。最新の情報を再読み込みしてください。',
  )
  await expect(page.getByText('private detail')).toHaveCount(0)
})

test('refreshes an expired session before requesting runs', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'expired-token',
        refresh_token: 'refresh-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) - 30,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('https://issuer.example.test/.well-known/openid-configuration', (route) =>
    route.fulfill({
      json: {
        issuer: 'https://issuer.example.test',
        token_endpoint: 'https://issuer.example.test/token',
      },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  let refreshes = 0
  await page.route('https://issuer.example.test/token', (route) => {
    refreshes++
    expect(route.request().postData()).toContain('grant_type=refresh_token')
    return route.fulfill({
      json: { access_token: 'renewed-token', token_type: 'Bearer', expires_in: 3600 },
      headers: { 'Access-Control-Allow-Origin': '*' },
    })
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs**', (route) => {
    expect(route.request().headers().authorization).toBe('Bearer renewed-token')
    return route.fulfill({ json: { items: [], total: 0, limit: 20, offset: 0 } })
  })
  await page.goto('/tenants/tenant-1/runs')
  await expect(page.getByText('このページにCoding AgentのRunはありません。')).toBeVisible()
  expect(refreshes).toBe(1)
})

test('starts an authorization code login with PKCE', async ({ page }) => {
  await page.route('https://issuer.example.test/.well-known/openid-configuration', (route) =>
    route.fulfill({
      json: {
        issuer: 'https://issuer.example.test',
        authorization_endpoint: 'https://issuer.example.test/authorize',
      },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  let authorizationURL = ''
  await page.route('https://issuer.example.test/authorize**', (route) => {
    authorizationURL = route.request().url()
    return route.fulfill({ contentType: 'text/html', body: '<p>Mock sign in</p>' })
  })
  await page.goto('/tenants/tenant-1/runs')
  await page.getByRole('button', { name: 'ログイン' }).click()
  await expect(page.getByText('Mock sign in')).toBeVisible()
  const url = new URL(authorizationURL)
  expect(url.searchParams.get('response_type')).toBe('code')
  expect(url.searchParams.get('code_challenge_method')).toBe('S256')
  expect(url.searchParams.get('code_challenge')).toBeTruthy()
  expect(url.searchParams.get('state')).toBeTruthy()
})

test('expired session with rejected refresh asks for login', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'expired-token',
        refresh_token: 'invalid-refresh',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) - 30,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('https://issuer.example.test/.well-known/openid-configuration', (route) =>
    route.fulfill({
      json: {
        issuer: 'https://issuer.example.test',
        token_endpoint: 'https://issuer.example.test/token',
      },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  await page.route('https://issuer.example.test/token', (route) =>
    route.fulfill({
      status: 400,
      json: { error: 'invalid_grant' },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  let apiCalls = 0
  await page.route('**/v1/tenants/tenant-1/workload-runs**', (route) => {
    apiCalls++
    return route.abort()
  })
  await page.goto('/tenants/tenant-1/runs')
  await expect(page.getByRole('button', { name: 'ログイン' })).toBeVisible()
  expect(apiCalls).toBe(0)
  await expect
    .poll(() =>
      page.evaluate(() =>
        sessionStorage.getItem('oidc.user:https://issuer.example.test:test-client'),
      ),
    )
    .toBeNull()
})

test('does not display one tenant’s runs on another tenant route', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/*/workload-runs**', (route) => {
    const tenantA = route.request().url().includes('/tenant-a/')
    return route.fulfill({
      json: {
        items: tenantA
          ? [{ id: 'run-a', kind: 'agent', state: 'succeeded', updated_at: '2026-11-29T00:00:00Z' }]
          : [],
        total: tenantA ? 1 : 0,
        limit: 20,
        offset: 0,
      },
    })
  })
  await page.goto('/tenants/tenant-a/runs')
  await expect(page.getByRole('link', { name: 'run-a' })).toBeVisible()
  await page.goto('/tenants/tenant-b/runs')
  await expect(page.getByText('このページにCoding AgentのRunはありません。')).toBeVisible()
  await expect(page.getByRole('link', { name: 'run-a' })).toHaveCount(0)
})

test('selects an authorized tenant from the tenant list', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants?**', (route) =>
    route.fulfill({
      json: { items: [{ id: 'tenant-a', name: 'Team A', role: 'member' }], limit: 100, offset: 0 },
    }),
  )
  await page.route('**/v1/tenants/tenant-a/workload-runs**', (route) =>
    route.fulfill({ json: { items: [], total: 0, limit: 20, offset: 0 } }),
  )
  await page.goto('/')
  await expect(page.getByText('Team A')).toBeVisible()
  await page.getByRole('link', { name: 'Run 一覧' }).click()
  await expect(page).toHaveURL('/tenants/tenant-a/runs')
  await expect(page.getByRole('heading', { name: 'Run 一覧' })).toBeVisible()
})

test('an API 401 requests login and does not display stale runs', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'rejected-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs**', (route) =>
    route.fulfill({ status: 401 }),
  )
  await page.goto('/tenants/tenant-1/runs')
  await expect(page.getByRole('button', { name: 'ログイン' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Run 一覧' })).toHaveCount(0)
})

test('rejects an unsolicited authorization callback', async ({ page }) => {
  await page.goto('/auth/callback?code=untrusted&state=missing')
  await expect(page.getByText('ログインに失敗しました。')).toBeVisible()
  await expect(page).toHaveURL('/auth/callback')
})

test('logout waits for an in-flight refresh and removes the renewed session', async ({ page }) => {
  await page.addInitScript(() => {
    if (sessionStorage.getItem('test-seeded')) return
    sessionStorage.setItem('test-seeded', 'yes')
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'expired-token',
        refresh_token: 'refresh-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) - 30,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('https://issuer.example.test/.well-known/openid-configuration', (route) =>
    route.fulfill({
      json: {
        issuer: 'https://issuer.example.test',
        token_endpoint: 'https://issuer.example.test/token',
        authorization_endpoint: 'https://login.example.test/oauth2/authorize',
      },
      headers: { 'Access-Control-Allow-Origin': '*' },
    }),
  )
  let releaseRefresh!: () => void
  const refreshGate = new Promise<void>((resolve) => {
    releaseRefresh = resolve
  })
  let refreshStarted!: () => void
  const started = new Promise<void>((resolve) => {
    refreshStarted = resolve
  })
  await page.route('https://issuer.example.test/token', async (route) => {
    refreshStarted()
    await refreshGate
    await route.fulfill({
      json: { access_token: 'renewed-token', token_type: 'Bearer', expires_in: 3600 },
      headers: { 'Access-Control-Allow-Origin': '*' },
    })
  })
  await page.route('https://login.example.test/logout**', (route) =>
    route.fulfill({ status: 302, headers: { Location: 'http://127.0.0.1:4173/' } }),
  )
  await page.goto('/tenants/tenant-1/runs')
  await started
  await page.getByRole('button', { name: 'ログアウト' }).click()
  releaseRefresh()
  await expect(page).toHaveURL('/')
  await expect
    .poll(() =>
      page.evaluate(() =>
        sessionStorage.getItem('oidc.user:https://issuer.example.test:test-client'),
      ),
    )
    .toBeNull()
})

test('Owner can submit a revision-bound subprocess approval decision', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-approval/membership', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-approval',
        user_id: 'user-owner',
        role: 'owner',
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-approval/workload-runs/run-approval', (route) =>
    route.fulfill({
      json: {
        id: 'run-approval',
        kind: 'agent',
        state: 'waiting_approval',
        subprocess_type: 'speckit',
        updated_at: '2026-11-29T00:00:00Z',
        artifacts: [],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-approval/workload-runs/run-approval/subprocess', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-approval',
        workload_run_id: 'run-approval',
        available: true,
        subprocess: { type: 'speckit', version: '1' },
        state: 'waiting_approval',
        revision: 7,
        approval: { id: 'approval-1', revision: 7, summary: 'Review the plan' },
        updated_at: '2026-11-29T00:00:00Z',
      },
    }),
  )
  let requestBody: unknown
  await page.route(
    '**/v1/tenants/tenant-approval/workload-runs/run-approval/subprocess/approvals/approval-1/decision',
    async (route) => {
      expect(route.request().headers().authorization).toBe('Bearer test-token')
      requestBody = route.request().postDataJSON()
      await route.fulfill({ json: { state: 'queued', revision: 8, duplicate: false } })
    },
  )
  await page.goto('/tenants/tenant-approval/runs/run-approval')
  await expect(page.getByText('承認待ち: Review the plan (revision 7)')).toBeVisible()
  await page.getByRole('button', { name: '承認して再開' }).click()
  await expect(page.getByText('承認結果を記録し、次の実行をキューに登録しました。')).toBeVisible()
  expect(requestBody).toEqual({ decision: 'approve', expected_revision: 7 })
})

test('member does not see subprocess approval controls', async ({ page }) => {
  await page.addInitScript(() => {
    sessionStorage.setItem(
      'oidc.user:https://issuer.example.test:test-client',
      JSON.stringify({
        access_token: 'test-token',
        token_type: 'Bearer',
        expires_at: Math.floor(Date.now() / 1000) + 3600,
        profile: { sub: 'test-user' },
      }),
    )
  })
  await page.route('**/v1/tenants/tenant-member/membership', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-member',
        user_id: 'user-member',
        role: 'member',
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-member/workload-runs/run-member', (route) =>
    route.fulfill({
      json: {
        id: 'run-member',
        kind: 'agent',
        state: 'waiting_approval',
        subprocess_type: 'speckit',
        updated_at: '2026-11-29T00:00:00Z',
        artifacts: [],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-member/workload-runs/run-member/subprocess', (route) =>
    route.fulfill({
      json: {
        tenant_id: 'tenant-member',
        workload_run_id: 'run-member',
        available: true,
        subprocess: { type: 'speckit', version: '1' },
        state: 'waiting_approval',
        revision: 2,
        approval: { id: 'approval-member', revision: 2, summary: 'Review specification' },
        updated_at: '2026-11-29T00:00:00Z',
      },
    }),
  )
  await page.goto('/tenants/tenant-member/runs/run-member')
  await expect(page.getByText('承認待ち: Review specification (revision 2)')).toBeVisible()
  await expect(page.getByRole('button', { name: '承認して再開' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '却下して再開' })).toHaveCount(0)
})
