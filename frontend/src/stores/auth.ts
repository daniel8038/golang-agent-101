/**
 * 认证状态 —— 全局唯一的登录态持有者。
 *
 * Token 策略（与 ep17 后端语义对齐）：
 * - access_token 放内存（store），刷新页面即失效 → 用 refresh_token 静默续期；
 * - refresh_token 放 localStorage（key: nx.refresh），登出/过期时清除；
 * - 请求层通过 bindAuthHooks 与本 store 解耦，避免循环依赖。
 */
import { create } from 'zustand';
import { bindAuthHooks, http, refreshOnce } from '@/lib/request';
import type { LoginReq, RegisterReq, TokenPair, User } from '@/types/auth';

interface AuthState {
  /** 内存中的 access token */
  accessToken?: string;
  user?: User;
  /** 是否已完成首次启动的会话恢复（防路由守卫闪跳登录页） */
  bootstrapped: boolean;

  bootstrap: () => Promise<void>;
  login: (req: LoginReq) => Promise<void>;
  register: (req: RegisterReq) => Promise<void>;
  logout: () => Promise<void>;
  setToken: (token: string) => void;
  /** 登录态彻底过期：清 token，路由守卫自动跳登录页（由请求层回调） */
  expire: () => void;
}

const REFRESH_KEY = 'nx.refresh';

/**
 * 模块级单飞：React 18 StrictMode 下 effect 会挂载两次，bootstrap 被并发调用两次。
 * 后端 refresh_token 是一次性轮换（Redis 白名单 SREM 旧 token），两个并发 refresh
 * 必然一个成功一个 401，失败方再清掉 localStorage 就会把刚换到的新 token 一起删掉。
 * 并发调用共享同一次恢复即可根治。
 */
let bootstrapPromise: Promise<void> | null = null;

/** 用 localStorage 里的 refresh_token 恢复会话（access token 由请求层单飞通道换新）。 */
async function restoreSession(set: (patch: Partial<AuthState>) => void): Promise<void> {
  const refreshToken = localStorage.getItem(REFRESH_KEY);
  if (refreshToken) {
    // 复用请求层 refreshOnce：全局同一时刻只有一个 refresh 在飞；
    // 不走 http.post（retry401 默认 true，刷新接口自身 401 会级联触发 expire() 误删新 token）。
    const accessToken = await refreshOnce();
    if (accessToken) {
      try {
        const user = await http.get<User>('/me'); // token 已由请求层写入内存态
        set({ user });
      } catch {
        // 401 已由请求层刷新/过期逻辑收尾；这里只保证内存态一致，refresh_token 保留待下次恢复
        set({ accessToken: undefined, user: undefined });
      }
    } else if (localStorage.getItem(REFRESH_KEY) === refreshToken) {
      // 刷新失败由 bootstrap 自行收尾；仅当 token 未被别处（如其他 Tab）轮换时才清理，
      // 避免误删别人刚写入的新 token。
      localStorage.removeItem(REFRESH_KEY);
    }
  }
  set({ bootstrapped: true });
}

export const useAuth = create<AuthState>((set) => ({
  accessToken: undefined,
  user: undefined,
  bootstrapped: false,

  /** 应用启动时调用：用 localStorage 里的 refresh_token 恢复会话（并发调用共享同一次） */
  bootstrap: () => {
    bootstrapPromise ??= restoreSession(set);
    return bootstrapPromise;
  },

  login: async (req) => {
    const pair = await http.post<TokenPair>('/auth/login', req);
    localStorage.setItem(REFRESH_KEY, pair.refresh_token);
    set({ accessToken: pair.access_token });
    const user = await http.get<User>('/me');
    set({ user });
  },

  register: async (req) => {
    await http.post<{ id: number }>('/auth/register', req);
  },

  logout: async () => {
    try {
      await http.post('/auth/logout');
    } finally {
      localStorage.removeItem(REFRESH_KEY);
      set({ accessToken: undefined, user: undefined });
    }
  },

  setToken: (token) => set({ accessToken: token }),

  expire: () => {
    localStorage.removeItem(REFRESH_KEY);
    set({ accessToken: undefined, user: undefined });
  },
}));

// ---- 与请求层对接（一次性注入，避免循环依赖） ----
bindAuthHooks(
  () => useAuth.getState().accessToken,
  () => useAuth.getState().expire(),
  (t) => useAuth.getState().setToken(t),
);
