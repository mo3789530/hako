import { expect, test } from '@playwright/test'

test('generates and copies a Spec Kit configuration', async ({ page, context }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  await page.goto('/tenants/tenant-1/runs/new')
  await expect(page.getByLabel('Subprocess')).toHaveValue('direct')
  await page.getByLabel('Repository').fill('example/payments')
  await page.getByLabel('Task').fill('Implement issue #123')
  await page.getByLabel('Subprocess').selectOption('speckit')
  await expect(page.getByText('Specify → 承認 → Clarify → Plan → Tasks → 承認 → Implement')).toBeVisible()
  await page.getByRole('button', { name: '設定をコピー' }).click()
  await expect(page.getByRole('status')).toHaveText('コピーしました')
  const clipboard = await page.evaluate(() => navigator.clipboard.readText())
  expect(clipboard).toContain('repository: "example/payments"')
  expect(clipboard).toContain('subprocess: speckit')
  expect(clipboard).toContain('task: "Implement issue #123"')
})

test('handles unknown routes', async ({ page }) => {
  await page.goto('/missing')
  await expect(page.getByText('ページが見つかりません。')).toBeVisible()
})
