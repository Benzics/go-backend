package mail_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/munchdash/go-backend/internal/mail"
)

type funcSender func(ctx context.Context, msg mail.Message) error

func (f funcSender) Send(ctx context.Context, msg mail.Message) error {
	return f(ctx, msg)
}

func TestAsyncSender(t *testing.T) {
	t.Run("requires non-nil inner sender", func(t *testing.T) {
		if _, err := mail.NewAsyncSender(nil); err == nil {
			t.Fatal("expected error for nil inner sender")
		}
	})

	t.Run("returns immediately while slow delivery completes in background after request context cancels", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})
		delivered := make(chan mail.Message, 1)
		ctxErrCh := make(chan error, 1)

		sender, err := mail.NewAsyncSender(funcSender(func(ctx context.Context, msg mail.Message) error {
			close(started)
			<-release
			ctxErrCh <- ctx.Err()
			delivered <- msg
			return nil
		}), mail.WithAsyncWorkers(1), mail.WithAsyncQueueSize(4))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = sender.Close(context.Background())
		}()

		reqCtx, cancelReq := context.WithCancel(context.Background())
		recipients := []string{"chef@example.com"}

		start := time.Now()
		if err := sender.Send(reqCtx, mail.Message{
			To:      recipients,
			Subject: "KYB Approved",
			Text:    "Approved",
		}); err != nil {
			t.Fatalf("Send returned error: %v", err)
		}
		if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
			t.Fatalf("Send blocked for %v, expected immediate return", elapsed)
		}

		// Simulate HTTP request finishing and mutating caller slice before worker completes.
		cancelReq()
		recipients[0] = "mutated@example.com"

		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("background worker did not start delivery")
		}

		close(release)

		select {
		case gotErr := <-ctxErrCh:
			if gotErr != nil {
				t.Fatalf("background delivery context was cancelled: %v", gotErr)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for delivery context check")
		}

		select {
		case msg := <-delivered:
			if len(msg.To) != 1 || msg.To[0] != "chef@example.com" {
				t.Fatalf("delivered To = %v, want [chef@example.com]", msg.To)
			}
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for background delivery")
		}
	})

	t.Run("drains queued messages on Close and rejects sends after Close", func(t *testing.T) {
		var mu sync.Mutex
		var subjects []string

		sender, err := mail.NewAsyncSender(funcSender(func(_ context.Context, msg mail.Message) error {
			time.Sleep(15 * time.Millisecond)
			mu.Lock()
			subjects = append(subjects, msg.Subject)
			mu.Unlock()
			return nil
		}), mail.WithAsyncWorkers(2), mail.WithAsyncQueueSize(8))
		if err != nil {
			t.Fatal(err)
		}

		for _, subj := range []string{"One", "Two", "Three"} {
			if err := sender.Send(context.Background(), mail.Message{
				To:      []string{"chef@example.com"},
				Subject: subj,
				Text:    "Body",
			}); err != nil {
				t.Fatalf("Send(%s): %v", subj, err)
			}
		}

		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := sender.Close(closeCtx); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// Close must be idempotent.
		if err := sender.Close(closeCtx); err != nil {
			t.Fatalf("second Close: %v", err)
		}

		mu.Lock()
		gotCount := len(subjects)
		mu.Unlock()
		if gotCount != 3 {
			t.Fatalf("delivered %d messages before Close returned, want 3", gotCount)
		}

		err = sender.Send(context.Background(), mail.Message{
			To:      []string{"chef@example.com"},
			Subject: "Late",
			Text:    "Body",
		})
		if !errors.Is(err, mail.ErrAsyncClosed) {
			t.Fatalf("Send after Close err = %v, want ErrAsyncClosed", err)
		}
	})

	t.Run("returns ErrAsyncQueueFull without blocking when buffer is full", func(t *testing.T) {
		started := make(chan struct{})
		release := make(chan struct{})

		sender, err := mail.NewAsyncSender(funcSender(func(_ context.Context, _ mail.Message) error {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			return nil
		}), mail.WithAsyncWorkers(1), mail.WithAsyncQueueSize(1))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			close(release)
			_ = sender.Close(context.Background())
		}()

		msg := mail.Message{To: []string{"chef@example.com"}, Subject: "S", Text: "T"}

		// First message is picked up by the single worker and blocks on release.
		if err := sender.Send(context.Background(), msg); err != nil {
			t.Fatalf("first Send: %v", err)
		}
		<-started

		// Second message fills the queue of size 1.
		if err := sender.Send(context.Background(), msg); err != nil {
			t.Fatalf("second Send: %v", err)
		}

		// Third message fails immediately with ErrAsyncQueueFull.
		if err := sender.Send(context.Background(), msg); !errors.Is(err, mail.ErrAsyncQueueFull) {
			t.Fatalf("third Send err = %v, want ErrAsyncQueueFull", err)
		}
	})

	t.Run("validates message synchronously and survives worker errors and panics", func(t *testing.T) {
		delivered := make(chan string, 1)
		calls := 0

		sender, err := mail.NewAsyncSender(funcSender(func(_ context.Context, msg mail.Message) error {
			calls++
			switch calls {
			case 1:
				return errors.New("temporary resend outage")
			case 2:
				panic("unexpected panic")
			default:
				delivered <- msg.Subject
				return nil
			}
		}), mail.WithAsyncWorkers(1), mail.WithAsyncQueueSize(4))
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			_ = sender.Close(context.Background())
		}()

		if err := sender.Send(context.Background(), mail.Message{Subject: "Missing To", Text: "T"}); err == nil {
			t.Fatal("expected validation error for missing recipient")
		}

		for _, subj := range []string{"Fails", "Panics", "Succeeds"} {
			if err := sender.Send(context.Background(), mail.Message{
				To:      []string{"chef@example.com"},
				Subject: subj,
				Text:    "T",
			}); err != nil {
				t.Fatalf("Send(%s): %v", subj, err)
			}
		}

		select {
		case got := <-delivered:
			if got != "Succeeds" {
				t.Fatalf("delivered = %q, want Succeeds", got)
			}
		case <-time.After(time.Second):
			t.Fatal("worker did not continue after error and panic")
		}
	})

	t.Run("Close cancels in-flight delivery if shutdown timeout expires", func(t *testing.T) {
		started := make(chan struct{})
		cancelled := make(chan struct{})

		sender, err := mail.NewAsyncSender(funcSender(func(ctx context.Context, _ mail.Message) error {
			close(started)
			<-ctx.Done()
			close(cancelled)
			return ctx.Err()
		}), mail.WithAsyncWorkers(1), mail.WithAsyncQueueSize(1))
		if err != nil {
			t.Fatal(err)
		}

		if err := sender.Send(context.Background(), mail.Message{
			To:      []string{"chef@example.com"},
			Subject: "Hung",
			Text:    "T",
		}); err != nil {
			t.Fatal(err)
		}
		<-started

		closeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		if err := sender.Close(closeCtx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Close err = %v, want context.DeadlineExceeded", err)
		}

		select {
		case <-cancelled:
		case <-time.After(time.Second):
			t.Fatal("expected in-flight delivery context to be cancelled on Close timeout")
		}
	})
}
