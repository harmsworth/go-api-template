package user

import (
	"context"
	"errors"

	"github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

// repository 是基于 GORM 的 MySQL 实现。
// 它实现的 Repository 接口由消费者（service.go）定义——
// "消费者定义接口，提供者实现接口"，本文件只关心怎么读写 MySQL。
type repository struct {
	db *gorm.DB
}

// NewRepository 创建 Repository 实现。
// 它被 main.go 显式调用，依赖关系一目了然。
func NewRepository(db *gorm.DB) Repository {
	return &repository{db: db}
}

// Create 插入一条用户记录。
// 唯一键冲突（重复邮箱）会被翻译成领域错误 ErrEmailAlreadyExists。
func (r *repository) Create(ctx context.Context, u *User) error {
	if err := r.db.WithContext(ctx).Create(u).Error; err != nil {
		if isDuplicateKeyError(err) {
			return ErrEmailAlreadyExists
		}
		return err
	}
	return nil
}

// FindByID 按主键查询。
// gorm.ErrRecordNotFound 统一翻译成 ErrUserNotFound，
// Service 层就不需要知道 GORM 的存在。
func (r *repository) FindByID(ctx context.Context, id int64) (*User, error) {
	var u User
	if err := r.db.WithContext(ctx).First(&u, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &u, nil
}

func (r *repository) FindByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	if err := r.db.WithContext(ctx).Where("email = ?", email).First(&u).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUserNotFound
		}
		return nil, err
	}
	return &u, nil
}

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

// Update 保存整个结构体（v1 只有 display_name/password_hash 会被修改）。
func (r *repository) Update(ctx context.Context, u *User) error {
	if err := r.db.WithContext(ctx).Save(u).Error; err != nil {
		return err
	}
	return nil
}

func (r *repository) Delete(ctx context.Context, id int64) error {
	if err := r.db.WithContext(ctx).Delete(&User{}, id).Error; err != nil {
		return err
	}
	return nil
}

// isDuplicateKeyError 判断是否是 MySQL 唯一键冲突（错误码 1062）。
func isDuplicateKeyError(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}
