import { useState, useEffect } from 'react'

interface GitHubStats {
  stars: number
  forks: number
  contributors: number
  createdAt: string
  daysOld: number
  isLoading: boolean
  error: string | null
}

export function useGitHubStats(owner: string, repo: string): GitHubStats {
  const [stats, setStats] = useState<GitHubStats>({
    stars: 0,
    forks: 0,
    contributors: 0,
    createdAt: '',
    daysOld: 0,
    isLoading: true,
    error: null,
  })

  useEffect(() => {
    const fetchGitHubStats = async () => {
      try {
        // 获取仓库基本信息
        const repoRes = await fetch(`https://api.github.com/repos/${owner}/${repo}`)
        if (!repoRes.ok) throw new Error('Failed to fetch GitHub stats')
        const repoData = await repoRes.json()

        // 获取贡献者数量（大量数据用 Link 请求头技巧，小量用数组长度）
        // 由于客户端解析 Link 请求头不便暴露细节，
        // 我们尝试粗略计数，或直接用首页列表长度（最多 30 或 100）。
        // 为在不分页时获得更准确数量，通常检查以下响应的 'Link' 请求头：
        // https://api.github.com/repos/{owner}/{repo}/contributors?per_page=1&anon=true
        let contributorsCount = 0
        try {
          const contribRes = await fetch(`https://api.github.com/repos/${owner}/${repo}/contributors?per_page=1&anon=true`)
          const linkHeader = contribRes.headers.get('Link')
          if (linkHeader) {
            const match = linkHeader.match(/page=(\d+)>; rel="last"/)
            if (match) {
              contributorsCount = parseInt(match[1])
            }
          }
          // 如果没有 link 请求头，表示只有 1 页。
          if (contributorsCount === 0 && contribRes.ok) {
            // 获取列表计数（默认每页 30 条）
            // 实际上 per_page=1 只返回 1 条。
            // 应使用 per_page=100 获取，若 <100 则可得到准确数量。
            const listRes = await fetch(`https://api.github.com/repos/${owner}/${repo}/contributors?per_page=100&anon=true`)
            if (listRes.ok) {
              const list = await listRes.json()
              contributorsCount = list.length
            }
          }
        } catch (e) {
          console.warn('Failed to fetch contributors:', e)
        }

        // 计算自创建以来的天数
        const createdDate = new Date(repoData.created_at)
        const now = new Date()
        const diffTime = Math.abs(now.getTime() - createdDate.getTime())
        const diffDays = Math.ceil(diffTime / (1000 * 60 * 60 * 24))

        setStats({
          stars: repoData.stargazers_count,
          forks: repoData.forks_count,
          contributors: contributorsCount > 0 ? contributorsCount : 0, // Fallback
          createdAt: repoData.created_at,
          daysOld: diffDays,
          isLoading: false,
          error: null,
        })
      } catch (error) {
        console.error('Error fetching GitHub stats:', error)
        setStats((prev) => ({
          ...prev,
          isLoading: false,
          error: error instanceof Error ? error.message : 'Unknown error',
        }))
      }
    }

    fetchGitHubStats()
  }, [owner, repo])

  return stats
}
