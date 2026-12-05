import { expect, test } from '@playwright/test'

test('generates and copies a Spec Kit configuration', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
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
  await page.route('**/v1/tenants/tenant-1/github/installations', (route) =>
    route.fulfill({
      json: {
        installations: [
          {
            tenant_id: 'tenant-1',
            installation_id: 77,
            account_login: 'example',
            status: 'active',
            suspended: false,
            requested_by: 'test-user',
            requested_at: '2026-11-29T00:00:00Z',
            updated_at: '2026-11-29T00:00:00Z',
          },
        ],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-1/github/installations/77/repositories', (route) =>
    route.fulfill({
      json: {
        repositories: [
          {
            tenant_id: 'tenant-1',
            installation_id: 77,
            github_repository_id: 88,
            owner_login: 'example',
            repository_name: 'payments',
            default_branch: 'main',
            factory_enabled: true,
            preview_enabled: false,
            actions_runner_enabled: false,
            synchronized_at: '2026-11-29T00:00:00Z',
          },
          {
            tenant_id: 'tenant-1',
            installation_id: 77,
            github_repository_id: 89,
            owner_login: 'example',
            repository_name: 'disabled',
            default_branch: 'main',
            factory_enabled: false,
            preview_enabled: false,
            actions_runner_enabled: false,
            synchronized_at: '2026-11-29T00:00:00Z',
          },
        ],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-1/coding-agent/capabilities?*', (route) =>
    route.fulfill({
      json: {
        enabled: false,
        reason: 'agent_runs_disabled',
        supported_combinations: [],
      },
    }),
  )
  await page.goto('/tenants/tenant-1/runs/new')
  await expect(page.getByLabel('Subprocess')).toHaveValue('direct')
  await expect(page.getByLabel('GitHub Installation')).toHaveValue('77')
  await page.getByLabel('Repository').selectOption('88')
  await expect(page.getByText(/Coding Agent実行不可（agent_runs_disabled）/)).toBeVisible()
  await expect(page.getByLabel('Repository').locator('option')).toHaveCount(2)
  await page.getByLabel('Task').fill('Implement issue #123')
  await page.getByLabel('Subprocess').selectOption('speckit')
  await expect(
    page.getByText('Specify → 承認 → Clarify → Plan → Tasks → 承認 → Implement'),
  ).toBeVisible()
  await page.getByRole('button', { name: '設定をコピー' }).click()
  await expect(page.getByRole('status')).toHaveText('コピーしました')
  const clipboard = await page.evaluate(() => navigator.clipboard.readText())
  expect(clipboard).toContain('repository: "example/payments"')
  expect(clipboard).toContain('github_installation_id: 77')
  expect(clipboard).toContain('github_repository_id: 88')
  expect(clipboard).toContain('subprocess: speckit')
  expect(clipboard).toContain('task: "Implement issue #123"')
})

test('creates an Agent Run only for a server-advertised configuration', async ({
  page,
  context,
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
  await page.route('**/v1/tenants/tenant-1/github/installations', (route) =>
    route.fulfill({
      json: {
        installations: [
          {
            tenant_id: 'tenant-1',
            installation_id: 77,
            account_login: 'example',
            status: 'active',
            suspended: false,
            requested_by: 'test-user',
            requested_at: '2026-11-29T00:00:00Z',
            updated_at: '2026-11-29T00:00:00Z',
          },
        ],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-1/github/installations/77/repositories', (route) =>
    route.fulfill({
      json: {
        repositories: [
          {
            tenant_id: 'tenant-1',
            installation_id: 77,
            github_repository_id: 88,
            owner_login: 'example',
            repository_name: 'payments',
            default_branch: 'main',
            factory_enabled: true,
            preview_enabled: false,
            actions_runner_enabled: false,
            synchronized_at: '2026-11-29T00:00:00Z',
          },
        ],
      },
    }),
  )
  await page.route('**/v1/tenants/tenant-1/coding-agent/capabilities?*', (route) =>
    route.fulfill({
      json: {
        enabled: true,
        supported_combinations: [
          { runtime: 'agentcore', agent: 'hako-coding-agent', subprocess: 'direct' },
        ],
        defaults: { runtime: 'agentcore', agent: 'hako-coding-agent', subprocess: 'direct' },
      },
    }),
  )
  const run = {
    id: 'run_web_12345678',
    tenant_id: 'tenant-1',
    kind: 'agent',
    runtime_class: 'standard',
    subprocess_type: 'direct',
    subprocess_version: '1',
    trust_level: 'untrusted',
    desired_state: 'running',
    state: 'pending',
    timeout_seconds: 1800,
    timeout_at: '2026-11-29T00:30:00Z',
    revision: 1,
    created_at: '2026-11-29T00:00:00Z',
    updated_at: '2026-11-29T00:00:00Z',
    artifacts: [],
  }
  let posted = false
  await page.route('**/v1/tenants/tenant-1/coding-agent/runs', async (route) => {
    const request = route.request()
    const body = request.postDataJSON()
    expect(request.method()).toBe('POST')
    expect(request.headers()['idempotency-key']?.length).toBeGreaterThanOrEqual(16)
    expect(body).toMatchObject({
      github_installation_id: 77,
      github_repository_id: 88,
      commit_sha: 'a'.repeat(40),
      task: 'Fix issue 123',
      runtime: 'agentcore',
      agent: 'hako-coding-agent',
      subprocess: 'direct',
    })
    posted = true
    await route.fulfill({ status: 202, json: run })
  })
  await page.route('**/v1/tenants/tenant-1/workload-runs/run_web_12345678', (route) =>
    route.fulfill({ json: run }),
  )
  await page.goto('/tenants/tenant-1/runs/new')
  await page.getByLabel('Repository').selectOption('88')
  await expect(page.getByText('実行可能: agentcore / hako-coding-agent / direct')).toBeVisible()
  await page.getByLabel('Task').fill('Fix issue 123')
  await page.getByLabel('Commit SHA').fill('a'.repeat(40))
  await page.getByRole('button', { name: 'Coding Agent Runを作成' }).click()
  await expect(page).toHaveURL(/\/tenants\/tenant-1\/runs\/run_web_12345678$/)
  await expect(page.getByText('状態 pending')).toBeVisible()
  expect(posted).toBe(true)
})

test('handles unknown routes', async ({ page }) => {
  await page.goto('/missing')
  await expect(page.getByText('ページが見つかりません。')).toBeVisible()
})
