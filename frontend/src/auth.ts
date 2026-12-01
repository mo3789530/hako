import { UserManager, WebStorageStateStore } from 'oidc-client-ts'

const authority = import.meta.env.VITE_COGNITO_ISSUER
const clientId = import.meta.env.VITE_COGNITO_CLIENT_ID

export const auth =
  authority && clientId
    ? new UserManager({
        authority,
        client_id: clientId,
        redirect_uri: new URL('/auth/callback', window.location.origin).href,
        response_type: 'code',
        scope: 'openid email profile hako/api',
        userStore: new WebStorageStateStore({ store: window.sessionStorage }),
        automaticSilentRenew: false,
      })
    : null

let renewal: ReturnType<UserManager['signinSilent']> | null = null
let loggingOut = false
let sessionGeneration = 0

export async function accessToken(): Promise<string | null> {
  if (!auth || loggingOut) return null
  const generation = sessionGeneration
  let user = await auth.getUser()
  if (generation !== sessionGeneration || loggingOut) return null
  if (user?.expired && user.refresh_token) {
    renewal ??= auth.signinSilent().finally(() => {
      renewal = null
    })
    try {
      user = await renewal
    } catch {
      if (!loggingOut && generation === sessionGeneration) {
        await auth.removeUser()
      }
      return null
    }
  }
  return !loggingOut && generation === sessionGeneration && user && !user.expired
    ? user.access_token
    : null
}

export async function clearSession(): Promise<void> {
  loggingOut = true
  sessionGeneration++
  try {
    await renewal?.catch(() => null)
    await auth?.removeUser()
  } finally {
    loggingOut = false
  }
}

export async function logoutURL(): Promise<string> {
  if (!auth || !clientId) throw new Error('Cognito is not configured')
  const authorizationEndpoint = await auth.metadataService.getAuthorizationEndpoint()
  const domain = new URL(authorizationEndpoint)
  if (domain.protocol !== 'https:') throw new Error('Invalid Cognito authorization endpoint')
  const logout = new URL('/logout', domain.origin)
  logout.searchParams.set('client_id', clientId)
  logout.searchParams.set('logout_uri', window.location.origin + '/')
  return logout.href
}
