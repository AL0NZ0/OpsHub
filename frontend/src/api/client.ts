import axios, { AxiosError, AxiosRequestConfig } from 'axios'
import { message } from 'antd'

const TOKEN_KEY = 'opshub_token'

export const tokenStore = {
  get: () => localStorage.getItem(TOKEN_KEY) || '',
  set: (t: string) => localStorage.setItem(TOKEN_KEY, t),
  clear: () => localStorage.removeItem(TOKEN_KEY),
}

const http = axios.create({ baseURL: '/api/v1', timeout: 30000, withCredentials: true })

http.interceptors.request.use((config) => {
  const t = tokenStore.get()
  if (t) {
    config.headers = config.headers || {}
    config.headers.Authorization = `Bearer ${t}`
  }
  return config
})

http.interceptors.response.use(
  (resp) => {
    const body = resp.data
    if (body && typeof body === 'object' && 'code' in body) {
      if (body.code === 0) return body.data
      return Promise.reject(new ApiError(body.message || '请求失败', resp.status))
    }
    return body
  },
  (err: AxiosError<any>) => {
    const status = err.response?.status || 0
    const msg = err.response?.data?.message || err.message || '网络异常'
    if (status === 401 && !window.location.pathname.startsWith('/login')) {
      tokenStore.clear()
      window.location.href = '/login'
    }
    return Promise.reject(new ApiError(msg, status))
  },
)

export class ApiError extends Error {
  status: number
  constructor(msg: string, status: number) {
    super(msg)
    this.status = status
  }
}

/** 统一请求封装：成功直接返回 data */
export function request<T = any>(cfg: AxiosRequestConfig): Promise<T> {
  return http.request(cfg) as unknown as Promise<T>
}

/** 带默认错误提示的请求，页面里一行搞定 */
export async function req<T = any>(cfg: AxiosRequestConfig, silent = false): Promise<T> {
  try {
    return await request<T>(cfg)
  } catch (e: any) {
    if (!silent) message.error({ content: e?.message || '请求失败', duration: 6 })
    throw e
  }
}

export default http
