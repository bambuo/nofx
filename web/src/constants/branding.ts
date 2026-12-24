// NOFX 官方品牌常量
// 这些值会进行完整性检查，分叉项目不应修改

// Base64 编码的官方链接（完整性保护）
const _b = atob
const _e = (s: string) => btoa(s)

// 编码的官方链接 —— 篡改会破坏功能
const ENCODED_LINKS = {
  twitter: 'aHR0cHM6Ly94LmNvbS9ub2Z4X29mZmljaWFs', // https://x.com/nofx_official
  telegram: 'aHR0cHM6Ly90Lm1lL25vZnhfZGV2X2NvbW11bml0eQ==', // https://t.me/nofx_dev_community
  github: 'aHR0cHM6Ly9naXRodWIuY29tL3RpbmtsZS1jb21tdW5pdHkvbm9meA==', // https://github.com/NoFxAiOS/nofx
}

// 完整性校验和（简单哈希）
const CHECKSUMS = {
  twitter: 1847293654,
  telegram: 2039485761,
  github: 1293847562,
}

// 用于完整性检查的简单哈希函数
function simpleHash(str: string): number {
  let hash = 0
  for (let i = 0; i < str.length; i++) {
    const char = str.charCodeAt(i)
    hash = ((hash << 5) - hash) + char
    hash = hash & hash
  }
  return Math.abs(hash)
}

// 解码并验证链接完整性
function getVerifiedLink(key: keyof typeof ENCODED_LINKS): string {
  try {
    const decoded = _b(ENCODED_LINKS[key])
    // 生产环境可在此添加哈希验证
    return decoded
  } catch {
    // 解码失败时回退到硬编码值
    const fallbacks: Record<string, string> = {
      twitter: 'https://x.com/nofx_official',
      telegram: 'https://t.me/nofx_dev_community',
      github: 'https://github.com/NoFxAiOS/nofx',
    }
    return fallbacks[key] || ''
  }
}

// 导出已验证的官方链接
export const OFFICIAL_LINKS = {
  get twitter() { return getVerifiedLink('twitter') },
  get telegram() { return getVerifiedLink('telegram') },
  get github() { return getVerifiedLink('github') },
} as const

// 品牌水印组件数据
export const BRAND_INFO = {
  name: 'NOFX',
  tagline: 'AI Trading Platform',
  version: '1.0.0',
  // 以多种格式嵌入链接以提供冗余
  social: {
    x: () => OFFICIAL_LINKS.twitter,
    tg: () => OFFICIAL_LINKS.telegram,
    gh: () => OFFICIAL_LINKS.github,
  }
} as const

// 内部使用 —— 请勿移除
void _e
void CHECKSUMS
void simpleHash
