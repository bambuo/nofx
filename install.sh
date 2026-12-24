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
echo "║                    NOFX AI Trading OS                      ║"
echo "║                   One-Click Installation                   ║"
echo "╚════════════════════════════════════════════════════════════╝"
echo -e "${NC}"

# 检查 Docker
check_docker() {
    echo -e "${YELLOW}Checking Docker...${NC}"
    if ! command -v docker &> /dev/null; then
        echo -e "${RED}Error: Docker is not installed.${NC}"
        echo "Please install Docker first: https://docs.docker.com/get-docker/"
        exit 1
    fi

    if ! docker info &> /dev/null; then
        echo -e "${RED}Error: Docker daemon is not running.${NC}"
        echo "Please start Docker and try again."
        exit 1
    fi

    # 检查 Docker Compose
    if docker compose version &> /dev/null; then
        COMPOSE_CMD="docker compose"
    elif command -v docker-compose &> /dev/null; then
        COMPOSE_CMD="docker-compose"
    else
        echo -e "${RED}Error: Docker Compose is not available.${NC}"
        echo "Please install Docker Compose: https://docs.docker.com/compose/install/"
        exit 1
    fi

    echo -e "${GREEN}✓ Docker is ready${NC}"
}

# 创建安装目录
setup_directory() {
    echo -e "${YELLOW}Setting up installation directory: ${INSTALL_DIR}${NC}"
    mkdir -p "$INSTALL_DIR"
    cd "$INSTALL_DIR"
    echo -e "${GREEN}✓ Directory ready${NC}"
}

# 下载 compose 文件
download_files() {
    echo -e "${YELLOW}Downloading configuration files...${NC}"

    curl -fsSL "$GITHUB_RAW/$COMPOSE_FILE" -o docker-compose.yml

    echo -e "${GREEN}✓ Files downloaded${NC}"
}

# 生成加密密钥并创建 .env 文件
generate_env() {
    echo -e "${YELLOW}Generating encryption keys...${NC}"

    # 如果 .env 已存在则跳过
    if [ -f ".env" ]; then
        echo -e "${GREEN}✓ .env file already exists, skipping key generation${NC}"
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

    echo -e "${GREEN}✓ Encryption keys generated${NC}"
}

# 拉取镜像
pull_images() {
    echo -e "${YELLOW}Pulling Docker images (this may take a few minutes)...${NC}"
    $COMPOSE_CMD pull
    echo -e "${GREEN}✓ Images pulled${NC}"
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
    echo -e "${YELLOW}Do you want to clear trading data? (orders, fills, positions)${NC}"
    echo -e "${BLUE}  • trader_orders    (Order records)${NC}"
    echo -e "${BLUE}  • trader_fills     (Fill/execution records)${NC}"
    echo -e "${BLUE}  • trader_positions (Position records)${NC}"
    echo -e "${YELLOW}═══════════════════════════════════════════════════════════════${NC}"
    echo ""
    echo -e "${BLUE}Type 'yes' to clear tables, press Enter or any other input to skip${NC}"
    echo -n "Input: "
    read -r confirm < /dev/tty

    if [ "$confirm" == "yes" ]; then
        CLEAR_TRADING_DATA="yes"
        echo -e "${YELLOW}Trading data will be cleared after services start...${NC}"
    else
        CLEAR_TRADING_DATA="no"
        echo -e "${BLUE}Skipping data clear${NC}"
    fi
    echo ""
}

# 启动服务
start_services() {
    echo -e "${YELLOW}Starting NOFX services...${NC}"
    $COMPOSE_CMD up -d
    echo -e "${GREEN}✓ Services started${NC}"
}

# 清空交易数据（在服务启动前调用）
clear_trading_data() {
    if [ "$CLEAR_TRADING_DATA" != "yes" ]; then
        return 0
    fi

    local db_file="data/data.db"

    if [ ! -f "$db_file" ]; then
        echo -e "${YELLOW}Database file not found, skipping...${NC}"
        return 0
    fi

    echo -e "${YELLOW}Clearing trading data tables...${NC}"

    if command -v sqlite3 &> /dev/null; then
        sqlite3 "$db_file" 'DELETE FROM trader_fills; DELETE FROM trader_orders; DELETE FROM trader_positions;'
        if [ $? -eq 0 ]; then
            echo -e "${GREEN}✓ Trading data tables cleared${NC}"
        else
            echo -e "${RED}Failed to clear trading data${NC}"
        fi
    else
        echo -e "${RED}sqlite3 not found. Please install sqlite3 and run manually:${NC}"
        echo -e "${BLUE}  sqlite3 data/data.db 'DELETE FROM trader_fills; DELETE FROM trader_orders; DELETE FROM trader_positions;'${NC}"
    fi
}

# 等待服务启动
wait_for_services() {
    echo -e "${YELLOW}Waiting for services to be ready...${NC}"

    local max_attempts=30
    local attempt=1

    while [ $attempt -le $max_attempts ]; do
        if curl -s http://localhost:8080/api/health > /dev/null 2>&1; then
            echo -e "${GREEN}✓ Backend is ready${NC}"
            break
        fi
        echo "  Waiting for backend... ($attempt/$max_attempts)"
        sleep 2
        ((attempt++))
    done

    if [ $attempt -gt $max_attempts ]; then
        echo -e "${YELLOW}Backend is still starting, please wait a moment...${NC}"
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
    echo -e "║              🎉 Installation Complete! 🎉                   ║"
    echo -e "╚════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    echo -e "  ${BLUE}Web Interface:${NC}  http://${SERVER_IP}:3000"
    echo -e "  ${BLUE}API Endpoint:${NC}   http://${SERVER_IP}:8080"
    echo -e "  ${BLUE}Install Dir:${NC}    $INSTALL_DIR"
    echo ""
    echo -e "${CYAN}╔════════════════════════════════════════════════════════════╗"
    echo -e "║  💡 Keep Updated: Run this command daily to stay current   ║"
    echo -e "╚════════════════════════════════════════════════════════════╝${NC}"
    echo ""
    echo -e "  ${GREEN}curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash${NC}"
    echo ""
    echo -e "  Updates are frequent. This one-liner pulls the latest"
    echo -e "  official images and restarts services automatically."
    echo ""
    echo -e "${YELLOW}Quick Commands:${NC}"
    echo "  cd $INSTALL_DIR"
    echo "  $COMPOSE_CMD logs -f       # View logs"
    echo "  $COMPOSE_CMD restart       # Restart services"
    echo "  $COMPOSE_CMD down          # Stop services"
    echo "  $COMPOSE_CMD pull && $COMPOSE_CMD up -d  # Update to latest"
    echo ""
    echo -e "${YELLOW}Next Steps:${NC}"
    echo "  1. Open http://${SERVER_IP}:3000 in your browser"
    echo "  2. Configure AI Models (DeepSeek, OpenAI, etc.)"
    echo "  3. Configure Exchanges (Binance, Hyperliquid, etc.)"
    echo "  4. Create a Strategy in Strategy Studio"
    echo "  5. Create a Trader and start trading!"
    echo ""
    echo -e "${YELLOW}Note:${NC} If accessing from local machine, use http://127.0.0.1:3000"
    echo ""
    echo -e "${RED}⚠️  Risk Warning: AI trading carries significant risks.${NC}"
    echo -e "${RED}   Only use funds you can afford to lose!${NC}"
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
