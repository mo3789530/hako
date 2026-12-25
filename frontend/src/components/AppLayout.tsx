import { Outlet } from '@tanstack/react-router'
import { useState } from 'react'
import { auth, clearSession, logoutURL } from '../auth'
import { queryClient } from '../queryClient'

export function AppLayout() {
  const [logoutError, setLogoutError] = useState('')
  const localAutoLogin = import.meta.env.VITE_HAKO_LOCAL_AUTO_LOGIN === 'true'

  async function logout() {
    await queryClient.cancelQueries()
    queryClient.clear()
    await clearSession()
    try {
      window.location.assign(await logoutURL())
    } catch {
      setLogoutError(
        'ローカルセッションを終了しました。認証サービスからログアウトできませんでした。',
      )
    }
  }

  return (
    <div className="min-h-screen bg-slate-50 text-slate-900">
      <header className="sticky top-0 z-20 border-b border-slate-200/80 bg-white/90 backdrop-blur">
        <div className="mx-auto flex h-16 max-w-7xl items-center justify-between px-5 sm:px-8">
          <a className="flex items-center gap-3 no-underline" href="/">
            <span className="grid size-9 place-items-center rounded-xl bg-indigo-600 text-sm font-black text-white shadow-sm">
              H
            </span>
            <span>
              <strong className="block text-sm font-bold tracking-tight text-slate-950">
                Hako
              </strong>
              <span className="block text-xs text-slate-500">Software Factory</span>
            </span>
          </a>
          <div className="flex items-center gap-4">
            <span className="hidden text-xs font-medium text-slate-500 sm:inline">
              {localAutoLogin ? 'ローカル開発ユーザー' : 'Coding Agent Console'}
            </span>
            {auth && !localAutoLogin && (
              <button className="button button-quiet" onClick={() => void logout()}>
                ログアウト
              </button>
            )}
          </div>
        </div>
      </header>
      {logoutError && (
        <p role="alert" className="mx-auto mt-4 max-w-7xl px-5 text-sm text-rose-700 sm:px-8">
          {logoutError}
        </p>
      )}
      <main className="mx-auto w-full max-w-7xl px-5 py-8 sm:px-8 sm:py-10">
        <Outlet />
      </main>
    </div>
  )
}
