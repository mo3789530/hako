import { useEffect, useState } from 'react'
import { auth } from '../auth'

export function LoginPage({ apiUnauthorized = false }: { apiUnauthorized?: boolean }) {
  const [error, setError] = useState('')
  const localAutoLogin = import.meta.env.VITE_HAKO_LOCAL_AUTO_LOGIN === 'true'
  const shouldAutoLogin = localAutoLogin && !apiUnauthorized
  useEffect(() => {
    if (!auth || !shouldAutoLogin) return
    void auth
      .signinRedirect({ state: { returnTo: window.location.pathname } })
      .catch(() => setError('ローカル開発ユーザーでログインできませんでした。'))
  }, [shouldAutoLogin])
  if (!auth)
    return (
      <p className="notice notice-warning">認証設定がありません。管理者に問い合わせてください。</p>
    )
  return (
    <section className="auth-card">
      <span className="eyebrow">HAKO WORKSPACE</span>
      <h1>開発ワークスペースへログイン</h1>
      <p>
        {apiUnauthorized
          ? 'API が現在の認証トークンを受け付けません。API とローカル IdP の issuer、client ID を確認してください。'
          : 'GitHub リポジトリと Workspace の実行状況を確認できます。'}
      </p>
      {shouldAutoLogin ? (
        <p className="notice notice-info mt-6" role="status">
          ローカル開発ユーザーでログイン中…
        </p>
      ) : (
        <button
          className="button button-primary mt-6 w-full"
          onClick={() =>
            void auth
              ?.signinRedirect({ state: { returnTo: window.location.pathname } })
              .catch(() => setError('ログインを開始できませんでした。'))
          }
        >
          {apiUnauthorized ? 'ログインをやり直す' : 'ログイン'}
        </button>
      )}
      {error && (
        <p role="alert" className="mt-4 text-sm text-rose-700">
          {error}
        </p>
      )}
    </section>
  )
}

export function CallbackPage() {
  const [error, setError] = useState('')
  useEffect(() => {
    if (!auth) return
    const callbackURL = window.location.href
    window.history.replaceState(null, '', window.location.pathname)
    void auth
      .signinRedirectCallback(callbackURL)
      .then((user) => {
        const state = user.state as { returnTo?: unknown } | undefined
        const path =
          typeof state?.returnTo === 'string' &&
          state.returnTo.startsWith('/') &&
          !state.returnTo.startsWith('//')
            ? state.returnTo
            : '/'
        window.location.replace(path)
      })
      .catch(() => setError('ログインに失敗しました。'))
  }, [])
  return (
    <section className="auth-card text-center" aria-live="polite">
      {error || (auth ? 'ログイン中…' : '認証設定がありません。')}
    </section>
  )
}
