# 本地开发常用命令。Windows 用户如果没装 make，可以直接复制对应命令到终端执行。

# golang-migrate 使用的 DSN（注意前缀是 mysql://）
# 不在这里带 time_zone 参数：它的值需要 % 编码（%27%2B00%3A00%27），
# 在 Windows 下会被 make 调用的 cmd 展开破坏。迁移 DDL 不依赖会话时区；
# 需要固定会话时区时，按 docs 里的完整命令直接在 PowerShell 中执行。
MIGRATE_DSN ?= mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC

.PHONY: buf-lint buf-generate test lint build run migrate-up migrate-down

# 校验 proto 文件
buf-lint:
	buf lint

# 生成 proto 产物：gen/go（Go 代码）+ gen/openapi/openapi.yaml（OpenAPI 3 文档）
# 需要 protoc-gen-go 与 protoc-gen-openapi，见 docs/level1/06-protobuf-buf.md
buf-generate:
	buf generate

# 运行所有测试（集成测试需要设置 MYSQL_TEST_DSN，见 docs/level1/13-testing.md）
test:
	go test ./...

# 静态检查
lint:
	go vet ./...

# 构建可执行文件到 bin/
build:
	go build -o bin/server.exe ./cmd/server

# 本地启动（先确保 MySQL 已启动且迁移已执行）
run:
	go run ./cmd/server

# 执行迁移（需要先安装 migrate CLI，见 docs/level1/05-migrate.md）
migrate-up:
	migrate -path migrations -database "$(MIGRATE_DSN)" up

# 回滚最近一次迁移
migrate-down:
	migrate -path migrations -database "$(MIGRATE_DSN)" down 1
