#!/usr/bin/env python3
"""
计算 Go 测试覆盖率并生成报告。

本脚本解析由 `go test -coverprofile` 生成的 coverage.out 文件，
提取覆盖率统计并生成格式化报告。
"""

import sys
import re
import os
from typing import Dict, List, Tuple


def parse_coverage_file(coverage_file: str) -> Tuple[float, Dict[str, float]]:
    """
    解析覆盖率输出文件并提取覆盖率数据。

    参数：
        coverage_file：coverage.out 文件路径

    返回：
        (total_coverage, package_coverage_dict) 元组
    """
    if not os.path.exists(coverage_file):
        print(f"Error: Coverage file {coverage_file} not found", file=sys.stderr)
        sys.exit(1)

    # 运行 go tool cover 获取覆盖率数据
    import subprocess

    try:
        result = subprocess.run(
            ['go', 'tool', 'cover', '-func', coverage_file],
            capture_output=True,
            text=True,
            check=True
        )
    except subprocess.CalledProcessError as e:
        print(f"Error running go tool cover: {e}", file=sys.stderr)
        sys.exit(1)

    lines = result.stdout.strip().split('\n')
    package_coverage = {}
    total_coverage = 0.0

    for line in lines:
        # 跳过空行
        if not line.strip():
            continue

        # 检查总覆盖率行
        if line.startswith('total:'):
            # 从 "total: (statements) XX.X%" 提取百分比
            match = re.search(r'(\d+\.\d+)%', line)
            if match:
                total_coverage = float(match.group(1))
            continue

        # 解析包/文件覆盖率
        # 格式："package/file.go:function statements coverage%"
        parts = line.split()
        if len(parts) >= 3:
            file_path = parts[0]
            coverage_str = parts[-1]

            # 从文件路径提取包名
            package = file_path.split(':')[0]
            package_name = '/'.join(package.split('/')[:-1]) if '/' in package else package

            # 提取覆盖率百分比
            match = re.search(r'(\d+\.\d+)%', coverage_str)
            if match:
                coverage_pct = float(match.group(1))

                # 按包聚合
                if package_name not in package_coverage:
                    package_coverage[package_name] = []
                package_coverage[package_name].append(coverage_pct)

    # 计算每个包的平均覆盖率
    package_avg = {
        pkg: sum(coverages) / len(coverages)
        for pkg, coverages in package_coverage.items()
    }

    return total_coverage, package_avg


def get_coverage_status(coverage: float) -> Tuple[str, str, str]:
    """
    根据百分比获取覆盖率状态。

    参数：
        coverage：覆盖率百分比

    返回：
        (emoji, status_text, badge_color) 元组
    """
    if coverage >= 80:
        return '🟢', 'excellent', 'brightgreen'
    elif coverage >= 60:
        return '🟡', 'good', 'yellow'
    elif coverage >= 40:
        return '🟠', 'fair', 'orange'
    else:
        return '🔴', 'needs improvement', 'red'


def generate_coverage_report(coverage_file: str, output_file: str) -> None:
    """
    生成 Markdown 格式的详细覆盖率报告。

    参数：
        coverage_file：coverage.out 文件路径
        output_file：输出的 Markdown 文件路径
    """
    import subprocess

    try:
        result = subprocess.run(
            ['go', 'tool', 'cover', '-func', coverage_file],
            capture_output=True,
            text=True,
            check=True
        )
    except subprocess.CalledProcessError as e:
        print(f"Error generating coverage report: {e}", file=sys.stderr)
        sys.exit(1)

    with open(output_file, 'w') as f:
        f.write("## Coverage by Package\n\n")
        f.write("```\n")
        f.write(result.stdout)
        f.write("```\n")


def set_github_output(name: str, value: str) -> None:
    """
    设置 GitHub Actions 输出变量。

    参数：
        name：输出变量名
        value：输出变量值
    """
    github_output = os.environ.get('GITHUB_OUTPUT')
    if github_output:
        with open(github_output, 'a') as f:
            f.write(f"{name}={value}\n")
    else:
        print(f"::set-output name={name}::{value}")


def main():
    """主入口。"""
    if len(sys.argv) < 2:
        print("Usage: calculate_coverage.py <coverage_file> [output_file]", file=sys.stderr)
        sys.exit(1)

    coverage_file = sys.argv[1]
    output_file = sys.argv[2] if len(sys.argv) > 2 else 'coverage_report.md'

    # 解析覆盖率数据
    total_coverage, package_coverage = parse_coverage_file(coverage_file)

    # 获取覆盖率状态
    emoji, status, badge_color = get_coverage_status(total_coverage)

    # 生成详细报告
    generate_coverage_report(coverage_file, output_file)

    # 输出结果
    print(f"Total Coverage: {total_coverage}%")
    print(f"Status: {status}")
    print(f"Badge Color: {badge_color}")

    # 设置 GitHub Actions 输出
    set_github_output('coverage', f'{total_coverage}%')
    set_github_output('coverage_num', str(total_coverage))
    set_github_output('status', status)
    set_github_output('emoji', emoji)
    set_github_output('badge_color', badge_color)

    # 打印各包明细
    if package_coverage:
        print("\nCoverage by Package:")
        for package, coverage in sorted(package_coverage.items()):
            print(f"  {package}: {coverage:.1f}%")


if __name__ == '__main__':
    main()
