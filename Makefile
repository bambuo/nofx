# NOFX 测试与开发 Makefile

.PHONY: help test test-backend test-frontend test-coverage clean

# 默认目标
help:
	@echo "NOFX 测试与开发命令"
	@echo ""
	@echo "测试："
	@echo "  make test                 - 运行全部测试（后端 + 前端）"
	@echo "  make test-backend         - 仅运行后端测试"
	@echo "  make test-frontend        - 仅运行前端测试"
	@echo "  make test-coverage        - 生成后端覆盖率报告"
	@echo ""
	@echo "构建："
	@echo "  make build                - 构建后端可执行文件"
	@echo "  make build-frontend       - 构建前端"
	@echo ""
	@echo "清理："
	@echo "  make clean                - 清理构建产物和测试缓存"

# =============================================================================
# 测试
# =============================================================================

# 运行所有测试
test:
	@echo "🧪 正在运行后端测试..."
	go test -v ./...
	@echo ""
	@echo "🧪 正在运行前端测试..."
	cd web && npm run test
	@echo "✅ 全部测试已完成"

# 仅运行后端测试
test-backend:
	@echo "🧪 正在运行后端测试..."
	go test -v ./...

# 仅运行前端测试
test-frontend:
	@echo "🧪 正在运行前端测试..."
	cd web && npm run test

# 覆盖率报告
test-coverage:
	@echo "📊 正在生成覆盖率报告..."
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html
	@echo "✅ 后端覆盖率报告：coverage.html"

# =============================================================================
# 构建
# =============================================================================

# 构建后端二进制文件
build:
	@echo "🔨 正在构建后端..."
	go build -o nofx
	@echo "✅ 后端构建完成：./nofx"

# 构建前端
build-frontend:
	@echo "🔨 正在构建前端..."
	cd web && npm run build
	@echo "✅ 前端构建完成：./web/dist"

# =============================================================================
# 开发
# =============================================================================

# 以开发模式运行后端
run:
	@echo "🚀 正在启动后端..."
	go run main.go

# 以开发模式运行前端
run-frontend:
	@echo "🚀 正在启动前端开发服务器..."
	cd web && npm run dev

# 格式化 Go 代码
fmt:
	@echo "🎨 正在格式化 Go 代码..."
	go fmt ./...
	@echo "✅ 代码格式化完成"

# 对 Go 代码执行 lint（需要 golangci-lint）
lint:
	@echo "🔍 正在检查 Go 代码..."
	golangci-lint run
	@echo "✅ 代码检查完成"

# =============================================================================
# 清理
# =============================================================================

clean:
	@echo "🧹 正在清理..."
	rm -f nofx
	rm -f coverage.out coverage.html
	rm -rf web/dist
	go clean -testcache
	@echo "✅ 清理完成"

# =============================================================================
# Docker 相关
# =============================================================================

# 构建 Docker 镜像
docker-build:
	@echo "🐳 正在构建 Docker 镜像..."
	docker compose build
	@echo "✅ Docker 镜像构建完成"

# 运行 Docker 容器
docker-up:
	@echo "🐳 正在启动 Docker 容器..."
	docker compose up -d
	@echo "✅ Docker 容器已启动"

# 停止 Docker 容器
docker-down:
	@echo "🐳 正在停止 Docker 容器..."
	docker compose down
	@echo "✅ Docker 容器已停止"

# 查看 Docker 日志
docker-logs:
	docker compose logs -f

# =============================================================================
# 依赖
# =============================================================================

# 下载 Go 依赖
deps:
	@echo "📦 正在下载 Go 依赖..."
	go mod download
	@echo "✅ 依赖下载完成"

# 更新 Go 依赖
deps-update:
	@echo "📦 正在更新 Go 依赖..."
	go get -u ./...
	go mod tidy
	@echo "✅ 依赖更新完成"

# 安装前端依赖
deps-frontend:
	@echo "📦 正在安装前端依赖..."
	cd web && npm install
	@echo "✅ 前端依赖安装完成"
