// Package mail 提供最小的邮件发送能力。
// 当前只有开发环境的 LogSender：它把邮件内容写进日志，不真正发送。
// 生产环境接入 SMTP / 第三方邮件服务时，新增一个实现即可，业务层不用改。
package mail

import (
	"context"
	"log/slog"
)

// LogSender 是开发环境实现：把邮件内容打印到日志。
// 注意：日志里会出现重置 token，只适合本地开发，生产必须替换成真实实现。
type LogSender struct{}

func NewLogSender() *LogSender { return &LogSender{} }

// SendPasswordReset 发送密码重置邮件。
// 这里只记录收件人和 token，方便本地复制 token 走完重置流程。
func (s *LogSender) SendPasswordReset(_ context.Context, to, token string) error {
	slog.Info("password reset mail (dev)", "to", to, "token", token)
	return nil
}
