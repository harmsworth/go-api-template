# 08 · 查询层 —— 分页、过滤、排序一次改完

## 1. 这一阶段做什么

把列表查询从“offset 分页”升级为：

- opaque keyset cursor；
- email / display_name 精确过滤；
- 单字段 asc/desc 排序；
- 存储、服务、Handler 调用点一次改完。

这是本系列唯一一篇把 Repository、Service、Handler 放在同一章讲的，因为
`Repository.List` 和 `Service.ListUsers` 是**编译期成对修改**的。

---

## 2. 为什么要做

### 2.1 offset 分页的问题

V1.0：

```sql
SELECT * FROM users ORDER BY id LIMIT 20 OFFSET 40;
```

问题：

- 深翻页要先扫过前 40 行，越翻越慢；
- 翻页期间有人增删，结果会重/漏；
- `page_token="40"` 是明文 offset，客户端可以随便改。

### 2.2 keyset 分页

```sql
SELECT * FROM users WHERE id > 20 ORDER BY id ASC LIMIT 20;
```

锚点是“上一页最后一条记录”，不是“第几行”。
深翻页仍然走索引，且增删不会导致错位。

### 2.3 过滤和排序

```text
email=alice@example.com
displayName=Alice
sort=create_time
desc=true
```

过滤和排序都使用独立参数：

- 过滤字段固定为 `email` / `display_name`，两者同时传时按 AND 组合；
- 排序字段 `sort` 会拼进 `ORDER BY`，不能用 `?` 占位符，所以必须白名单；
- 过滤值可以参数化，所以走 `?`

### 2.4 依赖谁 / 谁依赖它

```text
Repository.List（存储）
        ↓
Service.ListUsers（解析 token/email/displayName/sort/desc）
        ↓
Handler.ListUsers（读 query 参数）
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
```

测试在第 12 篇统一补。

---

## 4. 创建/修改什么文件

```text
修改：internal/user/service.go
修改：internal/user/repository.go
修改：internal/user/handler.go（Service 接口 + ListUsers 调用）
```

---

## 5. 把什么代码写进去

### 5.1 `service.go`：imports 调整

增加：

```go
	"encoding/json"
	"strings"
```

如果 `strconv` 已经不再使用（offset 解析删除后），把它删掉。

### 5.2 `service.go`：新增 Cursor 与 ListQuery

```go
// Cursor 是 opaque page_token 解码后的锚点。
// 默认按 id 排序时只用到 ID；按其他字段排序时，SortValue 保存上一页最后一条的排序值。
type Cursor struct {
	// ID 是上一页最后一条记录的数据库主键，永远参与锚点比较。
	ID int64
	// SortValue 是上一页最后一条记录在排序字段上的值；按 id 排序时为空。
	SortValue string
	// OrderField 是生成该 token 时使用的数据库排序列，用于翻页时校验排序一致性。
	OrderField string
	// OrderDesc 表示生成该 token 时的排序方向；false=ASC，true=DESC。
	OrderDesc bool
}

// ListQuery 是 Service 传给 Repository 的查询参数。
// 排序字段名只能是 Service 白名单里映射出的固定数据库列；过滤字段固定为两列，避免拼接用户输入。
type ListQuery struct {
	// Limit 是本页最多返回的条数，对应 SQL 的 LIMIT。
	Limit int
	// After 是上一页最后一条记录的锚点；nil 表示第一页。
	After *Cursor
	// Email 是精确匹配的邮箱；空字符串表示该条件不参与过滤。
	Email string
	// DisplayName 是精确匹配的昵称；空字符串表示该条件不参与过滤。
	DisplayName string
	// OrderField 是排序的数据库列名，只能来自 Service 白名单；默认是 "id"。
	OrderField string
	// OrderDesc 表示是否降序；false=ASC，true=DESC。
	OrderDesc bool
}
```

> 这两个类型放在 `service.go` 是因为 Repository 接口由 Service 定义；
> 实现文件 `repository.go` 只是使用它们。

### 5.3 `service.go`：修改 Repository 接口

```go
	List(ctx context.Context, query ListQuery) ([]*User, error)
```

### 5.4 `service.go`：新增白名单

```go
// orderableFields 是排序字段白名单。
// key 是 API 层字段名，value 是数据库列名。
var orderableFields = map[string]string{
	"id":           "id",
	"name":         "id",
	"email":        "email",
	"display_name": "display_name",
	"create_time":  "created_at",
	"update_time":  "updated_at",
}
```

### 5.5 `service.go`：替换 ListUsers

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
		// 不允许把按 A 字段排序的 token 用到 B 字段排序上，否则锚点没有意义。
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
	// keyset 分页不再查询 total：本页拿满 pageSize 条就认为可能还有下一页。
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

### 5.6 `service.go`：新增解析与 token 工具

```go
// resolveSortField 把 API 的 sort 参数映射成数据库列。
// 空字符串默认 id；白名单之外的值返回 ErrInvalidSort。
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

// sortValueOf 取出当前排序字段的值，用于构造下一页的锚点。
func sortValueOf(u *User, orderField string) string {
	switch orderField {
	case "email":
		return u.Email
	case "display_name":
		return u.DisplayName
	case "created_at":
		return formatDBTime(u.CreatedAt)
	case "updated_at":
		return formatDBTime(u.UpdatedAt)
	default:
		return ""
	}
}

// formatDBTime 把时间格式化成 MySQL 能直接比较的字符串（UTC）。
func formatDBTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.999999")
}

// pageTokenPayload 是 opaque page_token 的明文结构，编码前会做 base64。
type pageTokenPayload struct {
	ID    int64  `json:"id"`
	Sort  string `json:"sort,omitempty"`
	Order string `json:"order"`
	Desc  bool   `json:"desc,omitempty"`
}

func encodePageToken(cursor *Cursor) string {
	data, err := json.Marshal(pageTokenPayload{
		ID:    cursor.ID,
		Sort:  cursor.SortValue,
		Order: cursor.OrderField,
		Desc:  cursor.OrderDesc,
	})
	if err != nil {
		// Cursor 只包含 int64/string/bool，json.Marshal 不会失败。
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodePageToken(token string) (*Cursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, ErrInvalidPageToken
	}
	var payload pageTokenPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, ErrInvalidPageToken
	}
	if payload.ID <= 0 || payload.Order == "" {
		return nil, ErrInvalidPageToken
	}
	return &Cursor{
		ID:         payload.ID,
		SortValue:  payload.Sort,
		OrderField: payload.Order,
		OrderDesc:  payload.Desc,
	}, nil
}
```

### 5.7 `repository.go`：替换 List

```go
// List 按 ListQuery 查询一页用户。
//
// 过滤列固定为 email / display_name，排序字段已在 Service 层做过白名单校验，
// 这里不拼接用户输入，所有值一律走参数占位符，避免 SQL 注入。
func (r *repository) List(ctx context.Context, query ListQuery) ([]*User, error) {
	db := r.db.WithContext(ctx).Model(&User{})

	if query.Email != "" {
		db = db.Where("email = ?", query.Email)
	}
	if query.DisplayName != "" {
		db = db.Where("display_name = ?", query.DisplayName)
	}

	if query.After != nil {
		if query.OrderField == "id" {
			op := ">"
			if query.OrderDesc {
				op = "<"
			}
			db = db.Where("id "+op+" ?", query.After.ID)
		} else {
			// keyset 分页：按 (排序列, id) 做严格大于/小于，
			// id 作为第二排序键保证同一排序值下也能稳定前进。
			op := ">"
			if query.OrderDesc {
				op = "<"
			}
			column := query.OrderField
			db = db.Where(
				"("+column+" "+op+" ? OR ("+column+" = ? AND id "+op+" ?))",
				query.After.SortValue, query.After.SortValue, query.After.ID,
			)
		}
	}

	direction := "ASC"
	if query.OrderDesc {
		direction = "DESC"
	}
	order := query.OrderField + " " + direction
	if query.OrderField != "id" {
		// 非 id 排序时补 id 作为稳定分页的 tie-breaker。
		order += ", id " + direction
	}

	var users []*User
	if err := db.Order(order).Limit(query.Limit).Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}
```

### 5.8 Handler 边界同步：Service 接口

```go
	ListUsers(ctx context.Context, pageSize int, pageToken, email, displayName, sort string, desc bool) ([]*User, string, error)
```

### 5.9 Handler 边界同步：ListUsers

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
	// pageSize 解析逻辑不变
	// ...
	users, next, err := h.service.ListUsers(
		c.Request.Context(),
		int(req.PageSize),
		req.PageToken,
		req.GetEmail(),
		req.GetDisplayName(),
		req.Sort,
		req.Desc,
	)
	// ...
}
```

### 5.10 Handler 边界同步：mapError

```go
	case errors.Is(err, ErrInvalidPageToken):
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid page token")
	case errors.Is(err, ErrInvalidSort):
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid sort")
```

---

## 6. 解释关键代码

### 6.1 `ListQuery` 与 SQL 的对应

```text
Limit        → LIMIT
After        → 从上一页最后一条之后
Email        → WHERE email = ?（非空时）
DisplayName  → WHERE display_name = ?（非空时，与 Email 是 AND）
OrderField   → ORDER BY 哪个列
OrderDesc    → ASC / DESC
```

### 6.2 非 id 排序的 keyset

按 `email ASC, id ASC` 排序时，锚点是 `(email, id)`：

```sql
WHERE (
    email > 'b@example.com'
    OR (email = 'b@example.com' AND id > 20)
)
ORDER BY email ASC, id ASC
```

只写 `email > ?` 会跳过同 email 的下一行，所以需要 id tie-breaker。

### 6.3 为什么 token 要记录 order/desc

如果把按 id 排序的 token 用到 email 排序：

```text
token 里 id=20，但 email 排序的锚点可能完全不同
```

所以 `decodePageToken` 后要校验：

```go
if after.OrderField != orderField || after.OrderDesc != desc {
    return nil, "", ErrInvalidPageToken
}
```

### 6.4 为什么不再 COUNT

offset 分页需要 total 判断下一页。
keyset 用：

```go
if len(users) == pageSize {
    next = encodePageToken(...)
}
```

本页拿满就认为可能还有下一页。最后一页刚好满时会多一次空页请求，
这是用一次廉价请求换掉一次昂贵的 COUNT。

### 6.5 防注入的边界

```go
db.Where("email = ?", query.Email)
db.Where("display_name = ?", query.DisplayName)
```

- 过滤列在 `repository.go` 里硬编码为 `email` / `display_name`，不来自用户输入；
- `Email` / `DisplayName` 的值走 `?`，不拼进 SQL；
- `OrderField` 来自 Service 白名单（`orderableFields`），只可能是固定列名。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `service.go` 里有 `Cursor`、`ListQuery`、`resolveSortField`、`encodePageToken`；
- `repository.go` 的 `List` 只接收 `ListQuery`，不再有 `offset` / `Count`。

如果报 `cannot use offset ...`，说明旧的 `service.ListUsers` 或 Repository 接口没改；
如果报 `undefined: json`，说明 imports 没加 `encoding/json`。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 直接把 `sort` 拼进 `ORDER BY` | SQL 注入 |
| 非 id 排序只写 `WHERE sort > ?` | 同值记录被跳过 |
| DESC 时 id tie-breaker 仍用 `>` | 同值记录被跳过 |
| token 不记录 order/desc | 跨排序复用导致锚点错位 |
| 继续用 `COUNT` 判断下一页 | 白白多一次全表统计 |
| 继续用 `Offset` | 深翻页仍然慢 |
| 时间字段用 RFC3339 直接比较 | MySQL 解析可能不一致 |

---

## 9. 下一篇

查询层已经完成。下一篇 [09 服务层：授权](./09-service-authorization.md)
会把“本人或管理员”的判断下沉到 Service，并修复认证失败的 `Abort`。
