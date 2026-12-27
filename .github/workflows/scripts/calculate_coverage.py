#!/usr/bin/env python3
"""
计算 Go 测试覆盖率、生成报告，并执行覆盖率棘轮（ratchet）门禁。

用法：
  calculate_coverage.py <coverage_file> [output_file] [--baseline <path>] [--emit-baseline]

- 覆盖率按语句加权统计（直接解析 coverage.out，口径与 go tool cover 一致）。
- 棘轮门禁：当前总覆盖率低于基线文件（默认 docs/testing/coverage-baseline.txt）
  中的 total 时以非零退出码失败。分包条目仅作记录与告警，不参与硬门禁
  （避免重构搬移代码造成误报）。
- 覆盖率高于基线时只打印建议更新值，不自动修改基线文件（需人工确认）。
- --emit-baseline：按当前覆盖率输出基线文件内容（用于人工更新基线）。
"""

import argparse
import os
import subprocess
import sys
from typing import Dict, Optional, Tuple

DEFAULT_BASELINE = "docs/testing/coverage-baseline.txt"
# 容忍浮点舍入误差（百分点）
RATCHET_EPSILON = 0.05
# 分包下降告警阈值（百分点）
PACKAGE_WARN_DELTA = 0.5


def analyze_profile(coverage_file: str) -> Tuple[float, Dict[str, float], int, int]:
    """
    直接解析 coverage.out，按语句加权计算总覆盖率与分包覆盖率。

    返回：(total_pct, package_pct_dict, covered_stmts, total_stmts)
    """
    if not os.path.exists(coverage_file):
        print(f"错误：未找到覆盖率文件 {coverage_file}", file=sys.stderr)
        sys.exit(1)

    pkg_stmts: Dict[str, int] = {}
    pkg_covered: Dict[str, int] = {}
    total_stmts = 0
    covered_stmts = 0

    with open(coverage_file, 'r') as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith('mode:'):
                continue
            # 格式：file:startLine.startCol,endLine.endCol numStmts count
            parts = line.split()
            if len(parts) != 3:
                continue
            file_loc, stmts_s, count_s = parts
            try:
                num_stmts = int(stmts_s)
                count = int(count_s)
            except ValueError:
                continue
            path = file_loc.split(':', 1)[0]
            # 过滤 node_modules 里的第三方 Go 包（本地存在 node_modules 时
            # `go test ./...` 会将其纳入，但 CI 无 node_modules，须保持口径一致）。
            if '/node_modules/' in path or path.startswith('node_modules/'):
                continue
            pkg = path.rsplit('/', 1)[0] if '/' in path else '.'
            pkg_stmts[pkg] = pkg_stmts.get(pkg, 0) + num_stmts
            if count > 0:
                pkg_covered[pkg] = pkg_covered.get(pkg, 0) + num_stmts
                covered_stmts += num_stmts
            total_stmts += num_stmts

    total_pct = round(covered_stmts / total_stmts * 100, 2) if total_stmts else 0.0
    pkg_pct = {
        pkg: round(pkg_covered.get(pkg, 0) / stmts * 100, 2)
        for pkg, stmts in pkg_stmts.items()
        if stmts > 0
    }
    return total_pct, pkg_pct, covered_stmts, total_stmts


def parse_baseline(path: str) -> Optional[Tuple[float, Dict[str, float]]]:
    """解析基线文件；文件不存在或缺少 total 时返回 None。"""
    if not os.path.exists(path):
        return None
    total: Optional[float] = None
    packages: Dict[str, float] = {}
    with open(path, 'r') as f:
        for raw in f:
            line = raw.strip()
            if not line or line.startswith('#'):
                continue
            if line.startswith('total='):
                try:
                    total = float(line.split('=', 1)[1].strip())
                except ValueError:
                    continue
            elif line.startswith('package '):
                parts = line.split()
                if len(parts) == 3:
                    try:
                        packages[parts[1]] = float(parts[2])
                    except ValueError:
                        continue
    if total is None:
        return None
    return total, packages


def render_baseline(total_pct: float, package_pct: Dict[str, float]) -> str:
    """按当前统计渲染基线文件内容。"""
    lines = [
        "# NOFX Go 测试覆盖率基线（覆盖率棘轮门禁）",
        "#",
        "# 口径：与 .github/workflows/pr-go-test-coverage.yml 一致，",
        "#   DATA_ENCRYPTION_KEY=test-encryption-key-for-ci-only-not-production \\",
        "#   go test -race -coverprofile=coverage.out -covermode=atomic ./...",
        "#",
        "# 规则：",
        "#   - 当前总覆盖率低于 total 时 CI 失败（棘轮：只允许升，不允许降）。",
        "#   - package 行为分包快照，仅用于告警（下降超过 0.5 个百分点时提示），",
        "#     不参与硬门禁，避免重构搬移代码造成误报。",
        "#   - 覆盖率提升后，人工确认并执行以下命令更新本文件：",
        "#       python .github/workflows/scripts/calculate_coverage.py coverage.out report.md --emit-baseline > docs/testing/coverage-baseline.txt",
        f"total={total_pct}",
    ]
    for pkg in sorted(package_pct):
        lines.append(f"package {pkg} {package_pct[pkg]}")
    return '\n'.join(lines) + '\n'


def check_ratchet(
    total_pct: float,
    package_pct: Dict[str, float],
    baseline_path: str,
) -> Tuple[str, str]:
    """
    执行棘轮比较。返回 (gate_result, markdown_section)。

    gate_result 取值：pass / fail / skipped。
    """
    baseline = parse_baseline(baseline_path)
    if baseline is None:
        print(f"警告：未找到覆盖率基线文件 {baseline_path}，跳过棘轮检查", file=sys.stderr)
        return 'skipped', (
            "## 覆盖率棘轮检查\n\n"
            f"⚠️ 未找到基线文件 `{baseline_path}`，已跳过棘轮检查。\n"
        )

    base_total, base_packages = baseline
    delta = round(total_pct - base_total, 2)
    delta_str = f"{delta:+}" if delta != 0 else "0"

    lines = [
        "## 覆盖率棘轮检查",
        "",
        f"- 基线：`total={base_total}`",
        f"- 当前：`total={total_pct}`（{delta_str} 个百分点）",
    ]

    if total_pct + RATCHET_EPSILON < base_total:
        lines.append(f"- 结果：❌ 未通过——总覆盖率低于基线 `{base_total}%`（棘轮只允许上升）")
        gate = 'fail'
    else:
        lines.append("- 结果：✅ 通过（不低于基线）")
        gate = 'pass'

    # 分包下降仅告警（不参与硬门禁）
    declines = []
    for pkg, base_pct in base_packages.items():
        cur = package_pct.get(pkg)
        if cur is not None and cur + PACKAGE_WARN_DELTA < base_pct:
            declines.append(f"  - `{pkg}`：{base_pct}% → {cur}%")
    if declines:
        lines.append("")
        lines.append("### 分包覆盖率下降告警（不阻断）")
        lines.append("")
        lines.extend(declines)

    if delta > RATCHET_EPSILON:
        lines.append("")
        lines.append(
            f"### 基线更新建议\n\n覆盖率较基线提升，可（人工确认后）更新 `{baseline_path}`："
            f"将 `total={base_total}` 改为 `total={total_pct}`"
            "（或用 `--emit-baseline` 重新生成整个文件）。"
        )

    print(f"棘轮检查：{gate}（基线 {base_total}%，当前 {total_pct}%）")
    return gate, "\n".join(lines) + "\n"


def get_coverage_status(coverage: float) -> Tuple[str, str, str]:
    """根据百分比获取覆盖率状态。返回 (emoji, status_text, badge_color)。"""
    if coverage >= 80:
        return '🟢', '优秀', 'brightgreen'
    elif coverage >= 60:
        return '🟡', '良好', 'yellow'
    elif coverage >= 40:
        return '🟠', '一般', 'orange'
    else:
        return '🔴', '需要改进', 'red'


def generate_coverage_report(coverage_file: str, output_file: str, ratchet_md: str = "") -> None:
    """生成 Markdown 格式的详细覆盖率报告。"""
    try:
        result = subprocess.run(
            ['go', 'tool', 'cover', '-func', coverage_file],
            capture_output=True,
            text=True,
            check=True
        )
    except subprocess.CalledProcessError as e:
        print(f"生成覆盖率报告出错：{e}", file=sys.stderr)
        sys.exit(1)

    with open(output_file, 'w') as f:
        if ratchet_md:
            f.write(ratchet_md)
            f.write("\n")
        f.write("## 各包覆盖率\n\n")
        f.write("```\n")
        f.write(result.stdout)
        f.write("```\n")


def set_github_output(name: str, value: str) -> None:
    """设置 GitHub Actions 输出变量。"""
    github_output = os.environ.get('GITHUB_OUTPUT')
    if github_output:
        with open(github_output, 'a') as f:
            f.write(f"{name}={value}\n")
    else:
        print(f"::set-output name={name}::{value}")


def main():
    parser = argparse.ArgumentParser(description='计算 Go 覆盖率、生成报告并执行棘轮门禁')
    parser.add_argument('coverage_file', help='coverage.out 文件路径')
    parser.add_argument('output_file', nargs='?', default='coverage_report.md',
                        help='输出 Markdown 报告路径（默认 coverage_report.md）')
    parser.add_argument('--baseline', default=os.environ.get('COVERAGE_BASELINE', DEFAULT_BASELINE),
                        help=f'覆盖率基线文件路径（默认 {DEFAULT_BASELINE}）')
    parser.add_argument('--emit-baseline', action='store_true',
                        help='按当前覆盖率输出基线文件内容并退出（不执行棘轮检查）')
    args = parser.parse_args()

    total_coverage, package_coverage, covered, total_stmts = analyze_profile(args.coverage_file)

    if args.emit_baseline:
        sys.stdout.write(render_baseline(total_coverage, package_coverage))
        return

    emoji, status, badge_color = get_coverage_status(total_coverage)
    gate, ratchet_md = check_ratchet(total_coverage, package_coverage, args.baseline)

    generate_coverage_report(args.coverage_file, args.output_file, ratchet_md)

    print(f"总覆盖率：{total_coverage}%（{covered}/{total_stmts} 条语句）")
    print(f"状态：{status}")
    print(f"徽章颜色：{badge_color}")
    print(f"棘轮门禁：{gate}")

    set_github_output('coverage', f'{total_coverage}%')
    set_github_output('coverage_num', str(total_coverage))
    set_github_output('status', status)
    set_github_output('emoji', emoji)
    set_github_output('badge_color', badge_color)
    set_github_output('gate', gate)

    if package_coverage:
        print("\n各包覆盖率：")
        for package, coverage in sorted(package_coverage.items()):
            print(f"  {package}: {coverage:.1f}%")

    if gate == 'fail':
        print(
            f"\n❌ 覆盖率棘轮未通过：当前总覆盖率 {total_coverage}% 低于基线，"
            "请补充测试使覆盖率不低于基线。",
            file=sys.stderr,
        )
        sys.exit(1)


if __name__ == '__main__':
    main()
