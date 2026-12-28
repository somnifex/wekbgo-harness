.PHONY: help build run test clean docker-build-app docker-build-docreader docker-build-frontend docker-build-all docs

BINARY_NAME=wekbgo
MAIN_PATH=./cmd/server

help:
	@echo "WeKBGo Makefile"
	@echo "  build                 构建 Go 知识库服务"
	@echo "  run                   运行 Go 知识库服务"
	@echo "  test                  运行后端单元测试"
	@echo "  docs                  根据 Go 注释生成 Swagger JSON 和 YAML"
	@echo "  clean                 清理构建产物"
	@echo "  docker-build-app      构建后端 Docker 镜像"
	@echo "  docker-build-docreader 构建文档解析器 Docker 镜像"
	@echo "  docker-build-frontend 构建前端 Docker 镜像"
	@echo "  docker-build-all      构建所有 Docker 镜像"

build:
	go build -tags sqlite_fts5 -o $(BINARY_NAME) $(MAIN_PATH)

run: build
	./$(BINARY_NAME)

test:
	go test -tags sqlite_fts5 ./...

docs:
	go tool swag init -g cmd/server/main.go \
		--parseDependencyLevel 1 --parseInternal --parseFuncBody --exclude frontend,docreader \
		--overridesFile docs/swag.overrides --outputTypes json,yaml

clean:
	rm -f $(BINARY_NAME) $(BINARY_NAME).exe

docker-build-app:
	docker build -f docker/Dockerfile.app -t wekbgo/wekbgo:latest .

docker-build-docreader:
	docker build -f docker/Dockerfile.docreader -t wekbgo/wekbgo-docreader:latest .

docker-build-frontend:
	docker build -t wekbgo/wekbgo-ui:latest ./frontend

docker-build-all: docker-build-app docker-build-docreader docker-build-frontend
