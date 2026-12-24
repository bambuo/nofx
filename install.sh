#!/bin/bash
#
# NOFX 一键安装脚本
# https://github.com/NoFxAiOS/nofx
#
# 用法：
#   示例命令：curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash
#
# 或指定自定义目录：
#   示例命令：curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash -s -- /opt/nofx
#

set -e

# 颜色定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'  # 无颜色

# 默认安装目录
INSTALL_DIR="${1:-$HOME/nofx}"
COMPOSE_FILE="docker-compose.prod.yml"
GITHUB_RAW="https://raw.githubusercontent.com/NoFxAiOS/nofx/main"

echo -e "${BLUE}"
echo "╔════════════════════════════════════════════════════════════╗"
echo "║                    NOFX AI 交易系统                         ║"
echo "║                       一键安装                             ║"
echo "╚════════════════════════════════════════════════════════════╝"
echo -e "${NC}"

# 检查 Docker
check_docker() {
    echo -e "${YELLOW}正在检查 Docker...${NC}"
    if ! command -v docker &> /dev/null; then
        echo -e "${RED}错误：未安装 Docker。${NC}"
        echo "请先安装 Docker：https://docs.docker.com/get-docker/"
        exit 1
    fi

    if ! docker info &> /dev/null; then
        echo -e "${RED}错误：Docker 守护进程未运行。${NC}"
        echo "请启动 Docker 后重试。"
        exit 1
    fi

    # 检查 Docker Compose
    if docker compose version &> /dev/null; then
        COMPOSE_CMD="docker compose"
    elif command -v docker-compose &> /dev/null; then
        COMPOSE_CMD="docker-compose"
    else
        echo -e "${RED}错误：Docker Compose 不可用。${NC}"
        echo "请安装 Docker Compose：https://docs.docker.com/compose/install/"
        exit 1
    fi

    echo -e "${GREEN}✓ Docker 已就绪${NC}"
}

# 创建安装目录
setup_directory() {
    echo -e "${YELLOW}正在设置安装目录：${INSTALL_DIR}${NC}"
    mkdir -p "$INSTALL_DIR"
    cd "$INSTALL_DIR"
    echo -e "${GREEN}✓ 目录已就绪${NC}"
}

# 下载 compose 文件
download_files() {
    echo -e "${YELLOW}正在下载配置文件...${NC}"

    curl -fsSL "$GITHUB_RAW/$COMPOSE_FILE" -o docker-compose.yml

    echo -e "${GREEN}✓ 文件已下载${NC}"
}

# 生成加密密钥并创建 .env 文件
generate_env() {
    echo -e "${YELLOW}正在生成加密密钥...${NC}"

    # 如果 .env 已存在则跳过
    if [ -f ".env" ]; then
        echo -e "${GREEN}✓ .env 文件已存在，跳过密钥生成${NC}"
        return
    fi

    # 生成 JWT 密钥（32 字节，Base64）
    JWT_SECRET=$(openssl rand -base64 32)

    # 生成 AES 数据加密密钥（32 字节，Base64）
    DATA_ENCRYPTION_KEY=$(openssl rand -base64 32)

    # 生成 RSA 私钥（2048 位）
    RSA_PRIVATE_KEY=$(openssl genrsa 2048 2>/dev/null | tr '\n' '\\' | sed 's/\\/\\n/g' | sed 's/\\n$//')

    # 创建 .env 文件
    cat > .env << EOF
# NOFX 配置（自动生成）
# 生成时间：$(date -u +"%Y-%m-%dT%H:%M:%SZ")

# 服务器端口
NOFX_BACKEND_PORT=8080
NOFX_FRONTEND_PORT=3000

# 时区
TZ=Asia/Shanghai

# JWT 签名密钥
JWT_SECRET=${JWT_SECRET}

# AES-256 数据加密密钥（用于加密数据库中的 API 密钥）
DATA_ENCRYPTION_KEY=${DATA_ENCRYPTION_KEY}

# RSA 私钥（用于客户端与服务器之间的加密）
RSA_PRIVATE_KEY=${RSA_PRIVATE_KEY}
EOF

    echo -e "${GREEN}✓ 加密密钥已生成${NC}"
}

# 拉取镜像
pull_images() {
    echo -e "${YELLOW}正在拉取 Docker 镜像（可能需要几分钟）...${NC}"
    $COMPOSE_CMD pull
    echo -e "${GREEN}✓ 镜像已拉取${NC}"
}

# 询问用户是否要清空交易数据
ask_clear_trading_data() {
    local db_file="data/data.db"

    # 仅当数据库文件存在时询问
    if [ ! -f "$db_file" ]; then
        CLEAR_TRADING_DATA="no"
        return 0
    fi

    echo ""
    echo -e "${YELLOW}═══════════════════════════════════════════════════════════════${NC}"
    echo -e "${YELLOW}是否要清空交易数据？（订单、成交、仓位）${NC}"
    echo -e "${BLUE}  • trader_orders    （订单记录）${NC}"
    echo -e "${BLUE}  • trader_fills     （成交/执行记录）${NC}"
    echo -e "${BLUE}  • trader_positions （仓位记录）${NC}"
    echo -e "${YELLOW}═══════════════════════════════════════════════════════════════${NC}"
    echo ""
    echo -e "${BLUE}输入 'yes' 清空数据表，直接回车或输入其他内容则跳过${NC}"
    echo -n "输入："
    read -r confirm < /dev/tty

    if [ "$confirm" == "yes" ]; then
        CLEAR_TRADING_DATA="yes"
        echo -e "${YELLOW}交易数据将在服务启动后清空...${NC}"
    else
        CLEAR_TRADING_DATA="no"
        echo -e "${BLUE}跳过清空数据${NC}"
    fi
    echo ""
}

# 启动服务
start_services() {
    echo -e "${YELLOW}正在启动 NOFX 服务...${NC}"
    $COMPOSE_CMD up -d
    echo -e "${GREEN}✓ 服务已启动${NC}"
}

# 清空交易数据（在服务启动前调用）
clear_trading_data() {
    if [ "$CLEAR_TRADING_DATA" != "yes" ]; then
        return 0
    fi

    local db_file="data/data.db"

    if [ ! -f "$db_file" ]; then
        echo -e "${YELLOW}未找到数据库文件，跳过...${NC}"
        return 0
    fi

    echo -e "${YELLOW}正在清空交易数据表...${NC}"

    if command -v sqlite3 &> /dev/null; then
        sqlite3 "$db_file" 'DELETE FROM trader_fills; DELETE FROM trader_orders; DELETE FROM trader_positions;'
        if [ $? -eq 0 ]; then
            echo -e "${GREEN}✓ 交易数据表已清空${NC}"
        else
            echo -e "${RED}清空交易数据失败${NC}"
        fi
    else
        echo -e "${RED}未找到 sqlite3。请安装 sqlite3 后手动运行：${NC}"
        echo -e "${BLUE}  sqlite3 data/data.db 'DELETE FROM trader_fills; DELETE FROM trader_orders; DELETE FROM trader_positions;'${NC}"
    fi
}

# 等待服务启动
wait_for_services() {
    echo -e "${YELLOW}正在等待服务就绪...${NC}"

    local max_attempts=30
    local attempt=1

    while [ $attempt -le $max_attempts ]; do
        if curl -s http://localhost:8080/api/health > /dev/null 2>&1; then
            echo -e "${GREEN}✓ 后端已就绪${NC}"
            break
        fi
        echo "  正在等待后端...（$attempt/$max_attempts）"
        sleep 2
        ((attempt++))
    done

    if [ $attempt -gt $max_attempts ]; then
        echo -e "${YELLOW}后端仍在启动，请稍候...${NC}"
    fi
}

# 获取用于显示的服务器 IP
get_server_ip() {
    # 先尝试获取公网 IP
    local public_ip=$(curl -s --max-time 3 ifconfig.me 2>/dev/null || curl -s --max-time 3 icanhazip.com 2>/dev/null || echo "")

    # 如果没有公网 IP，尝试本地 IP
    if [ -z "$public_ip" ]; then
        if command -v ip &> /dev/null; then
            public_ip=$(ip route get 1 2>/dev/null | awk '{print $7}' | head -1)
        elif command -v hostname &> /dev/null; then
            public_ip=$(hostname -I 2>/dev/null | awk '{print $1}')
        fi
    fi

    echo "${public_ip:-127.0.0.1}"
}

# 输出成功消息
print_success() {
    local SERVER_IP=$(get_server_ip)

    echo ""
    echo -e "${GREEN}╔════════════════════════════════════════════════════════════╗"
    echo -e "║                  🎉 安装完成！🎉                          ║"
    echo -e "╚════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    echo -e "  ${BLUE}Web 界面：${NC}     http://${SERVER_IP}:3000"
    echo -e "  ${BLUE}API 地址：${NC}     http://${SERVER_IP}:8080"
    echo -e "  ${BLUE}安装目录：${NC}     $INSTALL_DIR"
    echo ""
    echo -e "${CYAN}╔════════════════════════════════════════════════════════════╗"
    echo -e "║  💡 保持更新：每日运行此命令以获取最新版本                 ║"
    echo -e "╚════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    echo -e "  ${GREEN}curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash${NC}"
    echo ""
    echo -e " 更新频繁。此一键命令会拉取最新的"
    echo -e " 官方镜像并自动重启服务。"
    echo ""
    echo -e "${YELLOW}常用命令：${NC}"
    echo "  cd $INSTALL_DIR"
    echo "  $COMPOSE_CMD logs -f       # 查看日志"
    echo "  $COMPOSE_CMD restart       # 重启服务"
    echo "  $COMPOSE_CMD down          # 停止服务"
    echo "  $COMPOSE_CMD pull && $COMPOSE_CMD up -d  # 更新到最新版本"
    echo ""
    echo -e "${YELLOW}后续步骤：${NC}"
    echo "  1. 在浏览器中打开 http://${SERVER_IP}:3000"
    echo "  2. 配置 AI 模型（DeepSeek、OpenAI 等）"
    echo "  3. 配置交易所（Binance、Hyperliquid 等）"
    echo "  4. 在策略工作室中创建策略"
    echo "  5. 创建交易员并开始交易！"
    echo ""
    echo -e "${YELLOW}提示：${NC} 如果从本机访问，请使用 http://127.0.0.1:3000"
    echo ""
    echo -e "${RED}⚠️  风险警告：AI 交易存在重大风险。${NC}"
    echo -e "${RED}   请仅使用您能够承受损失的资金！${NC}"
    echo ""
}

# 主流程
main() {
    check_docker
    setup_directory
    download_files
    generate_env
    pull_images
    ask_clear_trading_data
    clear_trading_data
    start_services
    wait_for_services
    print_success
}

main
