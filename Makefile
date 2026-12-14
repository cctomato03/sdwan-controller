# Web Basic 管理平台脚手架 —— 常用任务
# 说明：Windows 用户请使用 scripts/build.ps1，本 Makefile 面向 Linux / macOS / WSL。

SHELL := /bin/bash
# 去掉 tag 的 v 前缀，注入到二进制的是 1.0.0 而不是 v1.0.0
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null | sed 's/^v//' || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILT   ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X main.Version=$(VERSION) -X main.Commit=$(COMMIT) -X main.BuildTime=$(BUILT)

.PHONY: help
help:
	@echo "make web-install   安装前端依赖"
	@echo "make web-dev       前端开发服务器 (5173)"
	@echo "make server-dev    控制面开发服务器 (8080)"
	@echo "make build         构建本机架构单可执行文件 bin/"
	@echo "make build-all     构建 Ubuntu amd64+arm64 发布包 dist/"
	@echo "make build-dist    前后端分离构建（web/dist + bin/sdwan-controller）"
	@echo "make test          运行后端测试与 vet"
	@echo "make fmt           检查 gofmt 格式（CI 同款）"
	@echo "make test-bed      构建测试床二进制 testbed/artifacts/"
	@echo "make test-rt       运行 Docker 运行时测试套件"
	@echo "make docker        构建镜像 sdwan-controller:latest"
	@echo "make up / down     docker compose 启停（MySQL8 + Redis）"
	@echo "make up57 / down57 docker compose 启停（MySQL5.7 变体）"

web-install:
	cd web && pnpm install

web-dev:
	cd web && pnpm dev

server-dev:
	go run ./cmd/controller -c configs/config.yaml

# 本机架构（自动识别 x86_64 / aarch64）
build:
	bash scripts/build.sh bin

# 同时构建 Ubuntu amd64 + arm64 发布包（含 configs/docs/VERSION.txt）
build-all:
	bash scripts/build.sh --all

build-dist:
	cd web && pnpm build
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/sdwan-controller ./cmd/controller

test:
	go vet ./...
	go test ./... -count=1

# 与 .github/workflows/ci.yml 保持一致：任何未格式化文件即失败
fmt:
	@out=$$(gofmt -l ./cmd ./internal ./pkg); \
	if [ -n "$$out" ]; then echo "以下文件未通过 gofmt："; echo "$$out"; exit 1; fi; \
	echo "gofmt OK"

# 构建测试床所需的 controller / agent / nebula 二进制（不入库）
test-bed:
	bash testbed/build-artifacts.sh

# 运行 Docker 多容器运行时测试（需先 make test-bed 或从 Release 下载产物）
test-rt: test-bed
	bash testbed/run-tests.sh

docker:
	docker build -f deploy/Dockerfile -t sdwan-controller:latest .

up:
	docker compose -f deploy/docker-compose.yml up -d --build

down:
	docker compose -f deploy/docker-compose.yml down

up57:
	docker compose -f deploy/docker-compose.mysql57.yml up -d --build

down57:
	docker compose -f deploy/docker-compose.mysql57.yml down
