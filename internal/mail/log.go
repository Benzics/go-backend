package mail

import (
	"context"
	"log/slog"
)

// LogSender is a non-production fallback used when RESEND_KEY is not configured.
// It logs delivery metadata without logging email body contents.
type LogSender struct{}

func NewLogSender() *LogSender {
	return &LogSender{}
}

func (s *LogSender) Send(ctx context.Context, msg Message) error {
	slog.WarnContext(ctx, "email delivery skipped: RESEND_KEY is not configured",
		"to_count", len(msg.To),
		"subject", msg.Subject,
	)
	return nil
}
