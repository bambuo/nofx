#!/bin/bash

# ═══════════════════════════════════════════════════════════════
# NOFX AI 交易系统 —— Docker 管理脚本
# 用法：./start.sh [命令]
# ═══════════════════════════════════════════════════════════════

set -e

# ------------------------------------------------------------------------
# 颜色定义
# ------------------------------------------------------------------------
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
CYAN='\033[0;36m'
NC='\033[0m'  # 无颜色

# ------------------------------------------------------------------------
# 工具函数：彩色输出
# ------------------------------------------------------------------------
print_info() {
    echo -e "${BLUE}[信息]${NC} $1"
}

print_success() {
    echo -e "${GREEN}[成功]${NC} $1"
}

print_warning() {
    echo -e "${YELLOW}[警告]${NC} $1"
}

print_error() {
    echo -e "${RED}[错误]${NC} $1"
}

# ------------------------------------------------------------------------
# 检测：Docker Compose 命令（向后兼容）
# ------------------------------------------------------------------------
detect_compose_cmd() {
    if command -v docker compose &> /dev/null; then
        COMPOSE_CMD="docker compose"
    elif command -v docker-compose &> /dev/null; then
        COMPOSE_CMD="docker-compose"
    else
        print_error "未找到 Docker Compose。请先安装 Docker Compose。"
        exit 1
    fi
    print_info "使用 Docker Compose：$COMPOSE_CMD"
}

# ------------------------------------------------------------------------
# 校验：Docker 安装
# ------------------------------------------------------------------------
check_docker() {
    if ! command -v docker &> /dev/null; then
        print_error "未找到 Docker。请安装 Docker：https://docs.docker.com/get-docker/"
        exit 1
    fi

    detect_compose_cmd
    print_success "Docker 和 Docker Compose 已安装"
}

# ------------------------------------------------------------------------
# 校验：环境文件（.env）
# ------------------------------------------------------------------------
check_env() {
    if [ ! -f ".env" ]; then
        print_warning "未找到 .env，正在从模板复制..."
        cp .env.example .env
        print_info ".env 文件已创建"
    fi
    print_success "环境文件已存在"
}

# ------------------------------------------------------------------------
# 辅助函数：检查环境变量是否已设置且不是占位值
# ------------------------------------------------------------------------
is_env_configured() {
    local var_name="$1"
    local value=$(grep "^${var_name}=" .env 2>/dev/null | cut -d'=' -f2-)

    # 去除引号
    value=$(echo "$value" | tr -d '"'"'")

    # 检查是否为空
    if [ -z "$value" ]; then
        return 1
    fi

    # 检查占位值
    case "$value" in
        *your-*|*YOUR_*|*change-this*|*CHANGE_THIS*|*example*|*EXAMPLE*)
            return 1
            ;;
    esac

    return 0
}

# ------------------------------------------------------------------------
# 辅助函数：在 .env 文件中设置环境变量
# ------------------------------------------------------------------------
set_env_var() {
    local var_name="$1"
    local var_value="$2"

    if grep -q "^${var_name}=" .env 2>/dev/null; then
        if [[ "$OSTYPE" == "darwin"* ]]; then
            sed -i '' "s|^${var_name}=.*|${var_name}=${var_value}|" .env
        else
            sed -i "s|^${var_name}=.*|${var_name}=${var_value}|" .env
        fi
    else
        # 追加前确保 .env 以换行结尾
        if [ -s ".env" ] && [ "$(tail -c1 .env | wc -l)" -eq 0 ]; then
            echo "" >> .env
        fi
        echo "${var_name}=${var_value}" >> .env
    fi
}

# ------------------------------------------------------------------------
# 校验：.env 中的加密密钥
# ------------------------------------------------------------------------
check_encryption() {
    print_info "正在检查加密密钥..."

    local generated=false

    if ! is_env_configured "JWT_SECRET"; then
        print_warning "未设置 JWT_SECRET，正在生成..."
        local jwt_secret=$(openssl rand -base64 32)
        set_env_var "JWT_SECRET" "$jwt_secret"
        print_success "JWT_SECRET 已生成"
        generated=true
    fi

    if ! is_env_configured "DATA_ENCRYPTION_KEY"; then
        print_warning "未设置 DATA_ENCRYPTION_KEY，正在生成..."
        local data_key=$(openssl rand -base64 32)
        set_env_var "DATA_ENCRYPTION_KEY" "$data_key"
        print_success "DATA_ENCRYPTION_KEY 已生成"
        generated=true
    fi

    if ! is_env_configured "RSA_PRIVATE_KEY"; then
        print_warning "未设置 RSA_PRIVATE_KEY，正在生成..."
        local rsa_key=$(openssl genrsa 2048 2>/dev/null | awk '{printf "%s\\n", $0}')
        set_env_var "RSA_PRIVATE_KEY" "\"$rsa_key\""
        print_success "RSA_PRIVATE_KEY 已生成"
        generated=true
    fi

    if [ "$generated" = true ]; then
        echo ""
        print_success "缺失的密钥已生成并保存到 .env"
        print_warning "请妥善保管 .env —— 不要将其提交到版本控制"
        echo ""
    fi

    print_success "加密密钥正常"
    print_info "  • JWT_SECRET：正常"
    print_info "  • DATA_ENCRYPTION_KEY：正常"
    print_info "  • RSA_PRIVATE_KEY：正常"

    chmod 600 .env 2>/dev/null || true
}

# ------------------------------------------------------------------------
# 工具函数：读取环境变量
# ------------------------------------------------------------------------
read_env_vars() {
    if [ -f ".env" ]; then
        NOFX_FRONTEND_PORT=$(grep "^NOFX_FRONTEND_PORT=" .env 2>/dev/null | cut -d'=' -f2 || echo "3000")
        NOFX_BACKEND_PORT=$(grep "^NOFX_BACKEND_PORT=" .env 2>/dev/null | cut -d'=' -f2 || echo "8080")

        NOFX_FRONTEND_PORT=$(echo "$NOFX_FRONTEND_PORT" | tr -d '"'"'" | tr -d ' ')
        NOFX_BACKEND_PORT=$(echo "$NOFX_BACKEND_PORT" | tr -d '"'"'" | tr -d ' ')

        NOFX_FRONTEND_PORT=${NOFX_FRONTEND_PORT:-3000}
        NOFX_BACKEND_PORT=${NOFX_BACKEND_PORT:-8080}
    else
        NOFX_FRONTEND_PORT=3000
        NOFX_BACKEND_PORT=8080
    fi
}

# ------------------------------------------------------------------------
# 校验：数据库目录（data/）
# ------------------------------------------------------------------------
check_database() {
    if [ ! -d "data" ]; then
        print_warning "数据目录缺失，正在创建 data/..."
        install -m 700 -d data
        print_success "data/ 目录已创建"
    else
        print_success "数据目录已存在"
    fi
}

# ------------------------------------------------------------------------
# 服务管理：启动
# ------------------------------------------------------------------------
start() {
    echo ""
    echo -e "${CYAN}╔══════════════════════════════════════════════════════╗${NC}"
    echo -e "${CYAN}║            🚀 NOFX AI 交易机器人 —— 启动              ║${NC}"
    echo -e "${CYAN}╚══════════════════════════════════════════════════════╝${NC}"
    echo ""

    read_env_vars

    if [ ! -d "data" ]; then
        install -m 700 -d data
    fi

    echo -e "${CYAN}━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━${NC}"
    print_info "正在启动服务..."

    if [ "$1" == "--build" ]; then
        $COMPOSE_CMD up -d --build
    else
        $COMPOSE_CMD up -d
    fi

    echo ""
    echo -e "${GREEN}╔══════════════════════════════════════════════════════╗${NC}"
    echo -e "${GREEN}║  ✅ 启动成功！后续步骤：                             ║${NC}"
    echo -e "${GREEN}╚══════════════════════════════════════════════════════╝${NC}"
    echo ""
    echo "  1. 打开 Web 仪表盘，注册并完成配置"
    echo "  2. 在设置中添加 AI 模型和交易所"
    echo "  3. （可选）在 设置 → Telegram 中添加机器人令牌"
    echo ""
    echo -e " Web 仪表盘：${BLUE}http://localhost:${NOFX_FRONTEND_PORT}${NC}"
    echo -e " 查看日志：    ${YELLOW}./start.sh logs${NC}"
    echo -e " 停止服务：    ${YELLOW}./start.sh stop${NC}"
    echo ""
}

# ------------------------------------------------------------------------
# 服务管理：停止
# ------------------------------------------------------------------------
stop() {
    print_info "正在停止服务..."
    $COMPOSE_CMD stop
    print_success "服务已停止"
}

# ------------------------------------------------------------------------
# 服务管理：重启
# ------------------------------------------------------------------------
restart() {
    print_info "正在重启服务..."
    $COMPOSE_CMD restart
    print_success "服务已重启"
}

# ------------------------------------------------------------------------
# 监控：日志
# ------------------------------------------------------------------------
logs() {
    if [ -z "$2" ]; then
        $COMPOSE_CMD logs -f
    else
        $COMPOSE_CMD logs -f "$2"
    fi
}

# ------------------------------------------------------------------------
# 监控：状态
# ------------------------------------------------------------------------
status() {
    read_env_vars

    print_info "服务状态："
    $COMPOSE_CMD ps
    echo ""
    print_info "健康检查："
    curl -s "http://localhost:${NOFX_BACKEND_PORT}/api/health" | jq '.' || echo "后端未响应"
}

# ------------------------------------------------------------------------
# 维护：清理（破坏性）
# ------------------------------------------------------------------------
clean() {
    print_warning "此操作将删除所有容器和数据！"
    read -p "确认？(yes/no)：" confirm
    if [ "$confirm" == "yes" ]; then
        print_info "正在清理..."
        $COMPOSE_CMD down -v
        print_success "清理完成"
    else
        print_info "已取消"
    fi
}

# ------------------------------------------------------------------------
# 维护：更新
# ------------------------------------------------------------------------
update() {
    print_info "正在更新..."
    git pull
    $COMPOSE_CMD up -d --build
    print_success "更新完成"
}

# ------------------------------------------------------------------------
# 命令：重新生成所有密钥（强制）
# ------------------------------------------------------------------------
regenerate_keys() {
    print_warning "此操作将重新生成所有加密密钥！"
    print_warning "所有现有加密数据都将无法读取！"
    echo ""
    read -p "确认？(yes/no)：" confirm
    if [ "$confirm" != "yes" ]; then
        print_info "已取消"
        return
    fi

    check_env

    print_info "正在生成新密钥..."

    local jwt_secret=$(openssl rand -base64 32)
    set_env_var "JWT_SECRET" "$jwt_secret"
    print_success "JWT_SECRET 已生成"

    local data_key=$(openssl rand -base64 32)
    set_env_var "DATA_ENCRYPTION_KEY" "$data_key"
    print_success "DATA_ENCRYPTION_KEY 已生成"

    local rsa_key=$(openssl genrsa 2048 2>/dev/null | awk '{printf "%s\\n", $0}')
    set_env_var "RSA_PRIVATE_KEY" "\"$rsa_key\""
    print_success "RSA_PRIVATE_KEY 已生成"

    chmod 600 .env 2>/dev/null || true

    echo ""
    print_success "所有密钥已重新生成并保存到 .env"
    print_warning "请妥善保管 .env"
}

# ------------------------------------------------------------------------
# 帮助：用法信息
# ------------------------------------------------------------------------
show_help() {
    echo "NOFX AI 交易系统 - Docker 管理脚本"
    echo ""
    echo "用法：./start.sh [命令] [选项]"
    echo ""
    echo "命令："
    echo "  start [--build]    启动服务（可选：重新构建镜像）"
    echo "  stop               停止服务"
    echo "  restart            重启服务"
    echo "  logs [service]     查看日志（可选：backend / frontend）"
    echo "  status             查看服务状态"
    echo "  clean              删除所有容器和数据"
    echo "  update             拉取最新代码并重新构建"
    echo "  regenerate-keys    重新生成所有加密密钥（破坏性）"
    echo "  help               显示此帮助"
    echo ""
    echo "示例："
    echo "  ./start.sh start --build    # 构建并启动"
    echo "  ./start.sh logs backend     # 查看后端日志"
    echo "  ./start.sh status           # 检查状态"
    echo ""
    echo "首次使用："
    echo "  直接运行 ./start.sh —— 缺失的密钥会自动生成"
}

# ------------------------------------------------------------------------
# 主流程：命令分派
# ------------------------------------------------------------------------
main() {
    check_docker

    case "${1:-start}" in
        start)
            check_env
            check_encryption
            check_database
            start "$2"
            ;;
        stop)
            stop
            ;;
        restart)
            restart
            ;;
        logs)
            logs "$@"
            ;;
        status)
            status
            ;;
        clean)
            clean
            ;;
        update)
            update
            ;;
        regenerate-keys)
            regenerate_keys
            ;;
        help|--help|-h)
            show_help
            ;;
        *)
            print_error "未知命令：$1"
            show_help
            exit 1
            ;;
    esac
}

# 执行主流程
main "$@"
