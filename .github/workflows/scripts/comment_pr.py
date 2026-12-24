#!/usr/bin/env python3
"""
在 GitHub Pull Request 上发布或更新覆盖率报告评论。

此脚本生成格式化的覆盖率报告评论并发布到 PR，
如果已有覆盖率评论则更新现有评论。
"""

import os
import sys
import json
import requests
from typing import Optional


def read_file(file_path: str) -> str:
    """读取文件内容。"""
    try:
        with open(file_path, 'r') as f:
            return f.read()
    except FileNotFoundError:
        print(f"Warning: File {file_path} not found", file=sys.stderr)
        return ""


def generate_comment_body(coverage: str, emoji: str, status: str,
                          badge_color: str, coverage_report_path: str) -> str:
    """
    生成 PR 评论文本。

    参数：
        coverage：覆盖率百分比（例如 "75.5%"）
        emoji：状态 emoji
        status：状态文本
        badge_color：徽标颜色
        coverage_report_path：详细覆盖率报告路径

    返回：
        Markdown 格式的评论文本
    """
    coverage_report = read_file(coverage_report_path)

    # 对覆盖率百分比进行 URL 编码用于徽标
    coverage_encoded = coverage.replace('%', '%25')

    comment = f"""## {emoji} Go Test Coverage Report

**Total Coverage:** `{coverage}` ({status})

![Coverage](https://img.shields.io/badge/coverage-{coverage_encoded}-{badge_color})

<details>
<summary>📊 Detailed Coverage Report (click to expand)</summary>

{coverage_report}

</details>

### Coverage Guidelines
- 🟢 >= 80%: Excellent
- 🟡 >= 60%: Good
- 🟠 >= 40%: Fair
- 🔴 < 40%: Needs improvement

---
*This is an automated coverage report. The coverage requirement is advisory and does not block PR merging.*
"""
    return comment


def find_existing_comment(token: str, repo: str, pr_number: int) -> Optional[int]:
    """
    在 PR 中查找已有覆盖率评论。

    参数：
        token：GitHub token
        repo："owner/repo" 格式的仓库
        pr_number：Pull Request 编号

    返回：
        找到时返回评论 ID，否则返回 None
    """
    url = f"https://api.github.com/repos/{repo}/issues/{pr_number}/comments"
    headers = {
        'Authorization': f'token {token}',
        'Accept': 'application/vnd.github.v3+json'
    }

    try:
        response = requests.get(url, headers=headers)
        response.raise_for_status()
        comments = response.json()

        # 查找已有覆盖率评论
        for comment in comments:
            if (comment.get('user', {}).get('type') == 'Bot' and
                'Go Test Coverage Report' in comment.get('body', '')):
                return comment['id']

    except requests.exceptions.RequestException as e:
        print(f"Error fetching comments: {e}", file=sys.stderr)

    return None


def post_comment(token: str, repo: str, pr_number: int, body: str) -> bool:
    """
    向 PR 发布新评论。

    参数：
        token：GitHub token
        repo："owner/repo" 格式的仓库
        pr_number：Pull Request 编号
        body：评论文本

    返回：
        成功返回 True，否则返回 False
    """
    url = f"https://api.github.com/repos/{repo}/issues/{pr_number}/comments"
    headers = {
        'Authorization': f'token {token}',
        'Accept': 'application/vnd.github.v3+json'
    }
    data = {'body': body}

    try:
        response = requests.post(url, headers=headers, json=data)
        response.raise_for_status()
        print("✅ Coverage comment posted successfully")
        return True
    except requests.exceptions.RequestException as e:
        print(f"Error posting comment: {e}", file=sys.stderr)
        if hasattr(e, 'response') and e.response is not None:
            print(f"Response: {e.response.text}", file=sys.stderr)
        return False


def update_comment(token: str, repo: str, comment_id: int, body: str) -> bool:
    """
    更新已有评论。

    参数：
        token：GitHub token
        repo："owner/repo" 格式的仓库
        comment_id：要更新的评论 ID
        body：新的评论文本

    返回：
        成功返回 True，否则返回 False
    """
    url = f"https://api.github.com/repos/{repo}/issues/comments/{comment_id}"
    headers = {
        'Authorization': f'token {token}',
        'Accept': 'application/vnd.github.v3+json'
    }
    data = {'body': body}

    try:
        response = requests.patch(url, headers=headers, json=data)
        response.raise_for_status()
        print("✅ Coverage comment updated successfully")
        return True
    except requests.exceptions.RequestException as e:
        print(f"Error updating comment: {e}", file=sys.stderr)
        if hasattr(e, 'response') and e.response is not None:
            print(f"Response: {e.response.text}", file=sys.stderr)
        return False


def is_fork_pr(event_path: str) -> bool:
    """
    检查 PR 是否来自 Fork。

    参数：
        event_path：GitHub 事件 JSON 文件路径

    返回：
        是 Fork PR 返回 True，否则返回 False
    """
    try:
        with open(event_path, 'r') as f:
            event = json.load(f)

        pr = event.get('pull_request', {})
        head_repo = pr.get('head', {}).get('repo', {}).get('full_name')
        base_repo = pr.get('base', {}).get('repo', {}).get('full_name')

        return head_repo != base_repo
    except (FileNotFoundError, json.JSONDecodeError, KeyError) as e:
        print(f"Warning: Could not determine if fork PR: {e}", file=sys.stderr)
        return False


def main():
    """主入口。"""
    # 获取环境变量
    token = os.environ.get('GITHUB_TOKEN')
    repo = os.environ.get('GITHUB_REPOSITORY')
    event_path = os.environ.get('GITHUB_EVENT_PATH', '')

    # 获取参数
    if len(sys.argv) < 6:
        print("Usage: comment_pr.py <pr_number> <coverage> <emoji> <status> <badge_color> [coverage_report_path]",
              file=sys.stderr)
        sys.exit(1)

    pr_number = int(sys.argv[1])
    coverage = sys.argv[2]
    emoji = sys.argv[3]
    status = sys.argv[4]
    badge_color = sys.argv[5]
    coverage_report_path = sys.argv[6] if len(sys.argv) > 6 else 'coverage_report.md'

    # 校验环境
    if not token:
        print("Error: GITHUB_TOKEN environment variable not set", file=sys.stderr)
        sys.exit(1)

    if not repo:
        print("Error: GITHUB_REPOSITORY environment variable not set", file=sys.stderr)
        sys.exit(1)

    # 检查是否为 Fork PR
    if event_path and is_fork_pr(event_path):
        print("ℹ️  Fork PR detected - skipping comment (no write permissions)")
        sys.exit(0)

    # 生成评论文本
    comment_body = generate_comment_body(coverage, emoji, status, badge_color, coverage_report_path)

    # 检查已有评论
    existing_comment_id = find_existing_comment(token, repo, pr_number)

    # 发布或更新评论
    if existing_comment_id:
        print(f"Found existing comment (ID: {existing_comment_id}), updating...")
        success = update_comment(token, repo, existing_comment_id, comment_body)
    else:
        print("No existing comment found, creating new one...")
        success = post_comment(token, repo, pr_number, comment_body)

    sys.exit(0 if success else 1)


if __name__ == '__main__':
    main()
