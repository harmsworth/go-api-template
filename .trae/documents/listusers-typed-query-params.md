# ListUsers 查询参数 L1 化：过滤拆字段 + 排序拆 sort/desc

## 1. 概要

把 `GET /api/v1/users` 的查询方式从「DSL 字符串」改为「独立类型化参数」：

| 改前 | 改后 |
| --- | --- |
| `?filter=display_name = "alice"` | `?displayName=alice` |
| `?orderBy=create_time desc` | `?sort=create_time&desc=true` |

目标：让 `buf generate` 产出的 OpenAPI 里，每个过滤/排序参数都有类型和说明，前端可据此直接生成表单与排序控件，不必再向后端要字段清单。

本次是**破坏性替换**：不保留 `filter` / `orderBy` 旧参数（模板没有外部客户端，直接替换比维护双参数更干净）。

不改路由、不改响应结构、不改数据库、不改 `pageToken` 编解码逻辑。

## 2. 现状分析

- 契约：[user.proto#L48-L62](file:///d:/workSpace/dd/go-api-template/proto/user/v1/user.proto#L48-L62)
  当前 `ListUsersRequest` 有 `filter`（string）与 `order_by`（string），语义由注释描述。
- 生成物：`gen/go/user/v1/user.pb.go`、`gen/openapi/openapi.yaml`（`orderBy` 只有 `type: string` + 文本 description）。
- Handler：[handler.go#L230-L264](file:///d:/workSpace/dd/go-api-template/internal/user/handler.go#L230-L264)
  读 `pageToken` / `filter` / `orderBy`，手工解析 `pageSize`。
- Service：[service.go#L182-L234](file:///d:/workSpace/dd/go-api-template/internal/user/service.go#L182-L234)
  `parseOrderBy` / `parseFilter` 解析 DSL；白名单 `filterableFields` / `orderableFields`。
- Repository：[repository.go#L65-L109](file:///d:/workSpace/dd/go-api-template/internal/user/repository.go#L65-L109)
  `ListQuery.FilterField/FilterValue` 拼 `WHERE field = ?`。
- 错误：[errors.go#L25-L29](file:///d:/workSpace/dd/go-api-template/internal/user/errors.go#L25-L29)
  `ErrInvalidFilter`、`ErrInvalidOrderBy`。
- 测试：`service_test.go`（fakeRepository 模拟 FilterField；`TestServiceListUsersFilterAndOrder`）、`handler_test.go`（`?filter=` / `?orderBy=` 用例）、`repository_integration_test.go`（`FilterField: "email"`）。
- 文档：`docs/level2/04`、`08`、`10`、`12`、`13`、`14`，`docs/architecture.md`、`docs/next-step.md`、`docs/pagination-tokens.md`、`CODEBUDDY.md` 等均描述了旧参数。

## 3. 设计决策

1. **过滤**：两个独立参数 `email`、`display_name`（query 名为 `email` / `displayName`）。
   - 两者都传时按 **AND** 组合；
   - 空值（未传或 `?email=`）视为该条件不参与过滤。
2. **排序**：`sort`（string，白名单）+ `desc`（bool，默认 false=升序）。
   - `sort` 的**值**仍用 proto 字段名：`id | name | email | display_name | create_time | update_time`；
   - `name` 继续等价于 `id`；
   - 不传默认 `id` 升序；白名单外返回 400。
3. **`optional` 必加**：`optional string email/display_name`。否则非可选 proto3 string 的零值也会被 protovalidate 校验，导致「没传 email」被 `string.email = true` 判为 400。
4. **错误调整**：
   - 删除 `ErrInvalidFilter`（过滤条件已由固定字段 + proto 校验覆盖，不再需要 DSL 解析错误）；
   - `ErrInvalidOrderBy` 重命名为 `ErrInvalidSort`（文本 `user: invalid sort`），HTTP 映射仍是 400 `INVALID_ARGUMENT`，文案改为 `invalid sort`。
5. **字段号不复用**：旧 `filter=3`、`order_by=4` 用 `reserved 3, 4;` + `reserved "filter", "order_by";` 保留；新字段用 5–8。这是 protobuf 演进的正确做法，也作为模板教学点，避免以后误复用。
6. **不做的事**：不加 `sort` enum（URL 值会变成 `USER_SORT_FIELD_*`，难看且要额外映射）、不加元数据端点、不保留旧参数兼容层。

## 4. 实施步骤

### 4.1 修改 `proto/user/v1/user.proto`

替换 `ListUsersRequest`（保留 `page_size` / `page_token` 不变）：

```proto
message ListUsersRequest {
  // AIP-158 分页：page_size=0 表示使用服务端默认值（20）。
  int32 page_size = 1 [(buf.validate.field).int32 = {
    gte: 0
    lte: 100
  }];
  // page_token 是不透明令牌，客户端只能原样回传，不能解析或构造。
  string page_token = 2;

  // 旧版本曾使用 filter / order_by 字符串 DSL，已在下述版本改为独立参数。
  reserved 3, 4;
  reserved "filter", "order_by";

  // email 精确匹配。不传（或传空）表示该条件不参与过滤。
  optional string email = 5 [(buf.validate.field).string.email = true];

  // display_name 精确匹配。不传（或传空）表示该条件不参与过滤。
  optional string display_name = 6 [(buf.validate.field).string.min_len = 1];

  // sort 指定排序字段，取值为以下之一：
  //   id | name | email | display_name | create_time | update_time
  // 其中 name 等价于 id（资源名 users/{id} 按 id 排序）。
  // 不传时默认 id；传入白名单之外的值返回 400 INVALID_ARGUMENT。
  string sort = 7;

  // desc 指定排序方向：
  //   true  = 降序（DESC）
  //   false = 升序（ASC），默认值；不传等价于 false
  bool desc = 8;
}
```

同时把 `UserService` 里 `ListUsers` 的注释从「支持 filter、orderBy」改为「支持 email/displayName 过滤与 sort/desc 排序」，该注释会进入 OpenAPI 的 operation description。

### 4.2 重新生成代码

```powershell
buf lint
buf generate
```

产出并提交：`gen/go/user/v1/user.pb.go`、`gen/openapi/openapi.yaml`。
（生成需要联网拉取 buf.build 上的 protovalidate；若插件缺失，按 AGENTS.md 先 `go install protoc-gen-go` / `protoc-gen-openapi`。）

### 4.3 修改 `internal/user/errors.go`

- 删除 `ErrInvalidFilter`；
- `ErrInvalidOrderBy` → `ErrInvalidSort`，文本改为 `user: invalid sort`。

### 4.4 修改 `internal/user/service.go`

1. `ListQuery` 替换过滤字段：

```go
type ListQuery struct {
	Limit       int
	After       *Cursor
	// Email / DisplayName 为空字符串时表示该条件不参与过滤。
	Email       string
	DisplayName string
	OrderField  string
	OrderDesc   bool
}
```

2. 删除 `filterableFields`，保留 `orderableFields`（注释改为「排序字段白名单」）。

3. `ListUsers` 签名与实现：

```go
func (s *service) ListUsers(
	ctx context.Context,
	pageSize int,
	pageToken, email, displayName, sort string,
	desc bool,
) ([]*User, string, error) {
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	pageSize = min(pageSize, maxPageSize)

	orderField, err := resolveSortField(sort)
	if err != nil {
		return nil, "", err
	}

	var after *Cursor
	if pageToken != "" {
		after, err = decodePageToken(pageToken)
		if err != nil {
			return nil, "", err
		}
		if after.OrderField != orderField || after.OrderDesc != desc {
			return nil, "", ErrInvalidPageToken
		}
	}

	users, err := s.repo.List(ctx, ListQuery{
		Limit:       pageSize,
		After:       after,
		Email:       email,
		DisplayName: displayName,
		OrderField:  orderField,
		OrderDesc:   desc,
	})
	if err != nil {
		return nil, "", err
	}

	next := ""
	if len(users) == pageSize {
		last := users[len(users)-1]
		next = encodePageToken(&Cursor{
			ID:         last.ID,
			SortValue:  sortValueOf(last, orderField),
			OrderField: orderField,
			OrderDesc:  desc,
		})
	}
	return users, next, nil
}
```

4. 删除 `parseFilter`、`parseOrderBy`；新增：

```go
// resolveSortField 把 API 的 sort 参数映射成数据库列。
// 空字符串默认 id；白名单外返回 ErrInvalidSort。
func resolveSortField(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "id", nil
	}
	column, ok := orderableFields[raw]
	if !ok {
		return "", ErrInvalidSort
	}
	return column, nil
}
```

`Cursor`、`sortValueOf`、`formatDBTime`、`pageTokenPayload`、`encodePageToken` / `decodePageToken` 均保持不变。

### 4.5 修改 `internal/user/repository.go`

`List` 中把单字段过滤替换为两个固定列条件（字段名硬编码，值仍走占位符）：

```go
if query.Email != "" {
	db = db.Where("email = ?", query.Email)
}
if query.DisplayName != "" {
	db = db.Where("display_name = ?", query.DisplayName)
}
```

更新方法注释：字段名不再来自用户输入，而是固定的 `email` / `display_name`；排序的 `OrderField` 仍只来自 Service 白名单。

### 4.6 修改 `internal/user/handler.go`

1. `Service` 接口：

```go
ListUsers(ctx context.Context, pageSize int, pageToken, email, displayName, sort string, desc bool) ([]*User, string, error)
```

2. `ListUsers` 方法：

```go
// ListUsers GET /api/v1/users?pageSize=&pageToken=&email=&displayName=&sort=&desc=
func (h *Handler) ListUsers(c *gin.Context) {
	req := &userv1.ListUsersRequest{
		PageToken: c.Query("pageToken"),
		Sort:      c.Query("sort"),
	}
	if v := c.Query("email"); v != "" {
		req.Email = &v
	}
	if v := c.Query("displayName"); v != "" {
		req.DisplayName = &v
	}
	if v := c.Query("desc"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "desc must be a boolean")
			return
		}
		req.Desc = b
	}
	if v := c.Query("pageSize"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > int(^uint32(0)>>1) {
			writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "pageSize must be a non-negative integer")
			return
		}
		req.PageSize = int32(n)
	}
	if !h.validate(c, req) {
		return
	}

	users, next, err := h.service.ListUsers(
		c.Request.Context(),
		int(req.PageSize),
		req.PageToken,
		req.GetEmail(),
		req.GetDisplayName(),
		req.Sort,
		req.Desc,
	)
	// 后续构造 ListUsersResponse 与 writeProto 不变
}
```

3. `mapError`：
   - 删除 `ErrInvalidFilter` 分支；
   - `ErrInvalidOrderBy` 分支改为 `ErrInvalidSort`，文案 `invalid sort`。

### 4.7 更新测试

**`internal/user/service_test.go`**

- `fakeRepository.List`：把 `FilterField/FilterValue` 逻辑替换为两个 AND 条件：

```go
if query.Email != "" {
	filtered := make([]*User, 0, len(all))
	for _, u := range all {
		if u.Email == query.Email {
			filtered = append(filtered, u)
		}
	}
	all = filtered
}
if query.DisplayName != "" {
	filtered := make([]*User, 0, len(all))
	for _, u := range all {
		if u.DisplayName == query.DisplayName {
			filtered = append(filtered, u)
		}
	}
	all = filtered
}
```

- `TestServiceListUsersPagination`：所有调用补参数，例如
  `ListUsers(ctx, 2, "", "", "", "", false)`；
  跨排序 token 用例改为
  `ListUsers(ctx, 2, tokenForID, "", "", "email", true)`。
- `TestServiceListUsersFilterAndOrder`：
  - 过滤改为 `ListUsers(ctx, 10, "", "", "Bravo", "", false)`；
  - 排序改为 `ListUsers(ctx, 10, "", "", "", "email", true)`；
  - 「非法 filter」断言删除，替换为「非法 sort」：`ListUsers(ctx, 10, "", "", "", "password", false)` → `ErrInvalidSort`；
  - 新增一条 AND 用例：同时传 `email` 与 `displayName`，只匹配同时满足的记录。

**`internal/user/handler_test.go`**

- `TestHandlerListUsersFilterAndOrder`：
  - `?filter=...` → `?displayName=Bravo`（`url.QueryEscape` 可保留用于其它用例）；
  - `?orderBy=email%20desc` → `?sort=email&desc=true`；
  - 非法排序：`?sort=password` → 400；
  - 非法过滤改为 `?email=not-an-email` → 400（protovalidate 拦截）；
  - 新增 `?desc=maybe` → 400；
  - 新增 AND 过滤用例（`?email=...&displayName=...`）。
- 若 `net/url` 仅剩 pageToken 用例使用则保留 import；删除不再使用的分支即可。

**`internal/user/repository_integration_test.go`**

- `ListQuery{FilterField: "email", FilterValue: emails[1]}` → `ListQuery{Email: emails[1]}`。
- 其余排序、keyset 用例不变。

### 4.8 文档同步（全部需要改）

| 文件 | 改动 |
| --- | --- |
| `proto/user/v1/user.proto` | 见 4.1；同时更新 `rpc ListUsers` 注释 |
| `gen/openapi/openapi.yaml` | 由 `buf generate` 重新生成（勿手改） |
| `docs/level2/04-proto-contract.md` | 5.2 替换为新 `ListUsersRequest`；6.3「为什么是 string」改写为「为什么改成独立参数」，说明 `optional` 的必要性；6.4 删除「filter 值用 proto 字段名」，保留「sort 值用 proto 字段名、参数名 camelCase」 |
| `docs/level2/08-query-layer.md` | 2.3 参数示例、2.4 依赖图描述、5.2 `ListQuery`、5.4 白名单（删除 filterableFields）、5.5 `ListUsers`、5.6 解析函数（`resolveSortField` 替换两个 parse）、5.7 Repository 过滤、5.8 Service 接口、5.9 Handler、5.10 mapError、6.1 字段映射表、6.5 防注入边界、7 检查项、8 速查表（`order_by` → `sort`） |
| `docs/level2/10-handler-endpoints.md` | 5.6 mapError 片段；5.7「ListUsers 传 pageSize/pageToken/filter/orderBy」改为新参数 |
| `docs/level2/12-tests.md` | 5.1 fakeRepository 过滤描述与片段；5.7 集成测试示例 `orderBy=email desc` → `sort=email&desc=true` |
| `docs/level2/13-run-and-verify.md` | 过滤/排序/非法字段三组 curl；末尾 OpenAPI 参数检查列表 |
| `docs/level2/14-review.md` | 第 139 行问题改为「为什么过滤字段拆成固定参数后，过滤值仍然必须走占位符？」 |
| `docs/level2/00-overview.md` | 第 141 行文件说明、第 164 行接口表参数列 |
| `docs/level2/02-errors-and-storage.md` | 5.1 errors 片段：删除 `ErrInvalidFilter`、`ErrInvalidOrderBy` 改 `ErrInvalidSort`；第 108 行说明同步 |
| `docs/architecture.md` | 第 84–86 行命名约定（改为 `email`/`displayName`/`sort`/`desc`）；第 111–112 行错误映射表 |
| `docs/next-step.md` | 第 29 行、第 45–46 行 Filtering/Ordering 描述 |
| `docs/pagination-tokens.md` | 第 182–187 行：`orderBy` 改为 `sort`/`desc`；过滤描述改为独立参数 + AND |
| `docs/level1/06-protobuf-buf.md`、`docs/level1/07-protovalidate.md` | `ListUsers` 注释「支持 filter、orderBy」→「支持 email/displayName 过滤与 sort/desc 排序」 |
| `CODEBUDDY.md` | 第 79 行错误表（删 `ErrInvalidFilter`、改名 `ErrInvalidSort`）；第 96 行 token 绑定与过滤/排序描述 |
| `.codebuddy/agents/code-reviewer.md` | 第 36、38 行检查项改为「过滤参数是否固定字段、排序 `sort` 是否走白名单」 |
| `.codebuddy/skills/add-feature/references/checklist.md` | 第 41–42 行术语同步 |

不需要改：

- `README.md` / `README.en.md`（无旧参数示例，已确认）；
- `AGENTS.md`、`.trae/rules/*`（「过滤/排序字段白名单」「值走占位符」仍然成立）；
- `.trae/documents/` 下的历史计划记录（保持原样）；
- `internal/app/router.go`（路径与方法不变）。

## 5. 验证

按顺序执行：

```powershell
gofmt -l .
go build ./...
go vet ./...
go test ./...
buf lint
buf generate
```

- `gofmt -l .` 为空；
- 全部测试通过（未设 `MYSQL_TEST_DSN` 时集成测试为 SKIP）；
- `gen/openapi/openapi.yaml` 中 `/api/v1/users` 的 query 参数为 `pageSize`、`pageToken`、`email`、`displayName`、`sort`、`desc`，不再出现 `filter` / `orderBy`；
- 残留检查（允许命中历史 `.trae/documents/`）：

```powershell
Select-String -Path proto\user\v1\user.proto,internal\user\*.go,docs\**\*.md,CODEBUDDY.md -Pattern 'order_by|orderBy|FilterField|ErrInvalidFilter|ErrInvalidOrderBy'
```

手动冒烟（可选，需本地 MySQL 与已执行迁移）：

```powershell
# 登录拿 token
curl.exe -s -X POST http://localhost:9090/api/v1/auth/login -H "Content-Type: application/json" -d '{\"email\":\"alice@example.com\",\"password\":\"password123\"}'

# AND 过滤 + 排序
curl.exe "http://localhost:9090/api/v1/users?email=alice%40example.com&displayName=Alice&sort=create_time&desc=true" -H "Authorization: Bearer <token>"

# 非法 sort → 400 invalid sort
curl.exe -i "http://localhost:9090/api/v1/users?sort=password" -H "Authorization: Bearer <token>"

# 非法 desc → 400 desc must be a boolean
curl.exe -i "http://localhost:9090/api/v1/users?desc=maybe" -H "Authorization: Bearer <token>"

# 非法 email 格式 → 400（protovalidate）
curl.exe -i "http://localhost:9090/api/v1/users?email=not-an-email" -H "Authorization: Bearer <token>"
```

再验证 `pageToken` 仍与排序绑定：用 `sort=id` 拿到的 token 配 `sort=email&desc=true` 请求，应返回 400 `invalid page token`。

## 6. 风险与影响

- **破坏性 API 变更**：旧 `filter` / `orderBy` 不再生效（会被忽略，等同不传）。README 无相关示例，但若仓库外有调用方需同步通知；模板定位下可接受。
- **生成代码必须一起提交**：`gen/go` 与 `gen/openapi` 同步，否则 OpenAPI 与运行时不一致。
- **`optional` 与 protovalidate 的配合**：若误用非 optional 字段，未传 `email` 会触发邮箱格式校验失败；实现时必须按 4.1 加 `optional`。
- **文档漂移**：白名单在 `service.go`、排序取值写在 proto 注释，属两处；本次不引入元数据端点，后续可加一条测试断言 `orderableFields` 的 key 与注释列表一致（可选，不阻塞本次）。
- 无数据库迁移、无新增依赖、无路由变化。
