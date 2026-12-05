package mail

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"
)

const (
	defaultAsyncWorkers     = 4
	defaultAsyncQueueSize   = 256
	defaultAsyncSendTimeout = 20 * time.Second
)

var (
	// ErrAsyncClosed is returned when Send is called after AsyncSender has been closed.
	ErrAsyncClosed = errors.New("async mail sender: closed")
	// ErrAsyncQueueFull is returned when the outbound email buffer is full.
	ErrAsyncQueueFull = errors.New("async mail sender: queue is full")
)

// AsyncOption customizes an AsyncSender.
type AsyncOption func(*AsyncSender)

// WithAsyncWorkers sets the number of background worker goroutines delivering emails.
func WithAsyncWorkers(n int) AsyncOption {
	return func(s *AsyncSender) {
		if n > 0 {
			s.workers = n
		}
	}
}

// WithAsyncQueueSize sets the buffered queue capacity for pending outbound emails.
func WithAsyncQueueSize(n int) AsyncOption {
	return func(s *AsyncSender) {
		if n > 0 {
			s.queueSize = n
		}
	}
}

// WithAsyncSendTimeout sets the per-email delivery timeout used by background workers.
func WithAsyncSendTimeout(d time.Duration) AsyncOption {
	return func(s *AsyncSender) {
		if d > 0 {
			s.sendTimeout = d
		}
	}
}

// AsyncSender wraps a Sender so HTTP handlers enqueue emails immediately without
// waiting on outbound SMTP/API delivery, while a bounded worker pool delivers them
// in the background and drains cleanly on shutdown.
type AsyncSender struct {
	inner       Sender
	workers     int
	queueSize   int
	sendTimeout time.Duration

	mu     sync.RWMutex
	closed bool
	queue  chan Message

	baseCtx context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewAsyncSender constructs a background mail dispatcher wrapping inner.
func NewAsyncSender(inner Sender, opts ...AsyncOption) (*AsyncSender, error) {
	if inner == nil {
		return nil, errors.New("async mail sender: inner sender is required")
	}

	baseCtx, cancel := context.WithCancel(context.Background())
	s := &AsyncSender{
		inner:       inner,
		workers:     defaultAsyncWorkers,
		queueSize:   defaultAsyncQueueSize,
		sendTimeout: defaultAsyncSendTimeout,
		baseCtx:     baseCtx,
		cancel:      cancel,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	s.queue = make(chan Message, s.queueSize)
	for range s.workers {
		s.wg.Add(1)
		go s.worker()
	}

	return s, nil
}

// Send validates and enqueues msg for background delivery without blocking on network I/O.
func (s *AsyncSender) Send(_ context.Context, msg Message) error {
	if err := validateMessage(msg); err != nil {
		return err
	}

	msgCopy := Message{
		To:      slices.Clone(msg.To),
		Subject: msg.Subject,
		HTML:    msg.HTML,
		Text:    msg.Text,
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return ErrAsyncClosed
	}

	select {
	case s.queue <- msgCopy:
		return nil
	default:
		return ErrAsyncQueueFull
	}
}

// Close stops accepting new emails and waits for queued deliveries to finish
// until ctx expires. It is safe to call Close multiple times.
func (s *AsyncSender) Close(ctx context.Context) error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		s.cancel()
		return nil
	case <-ctx.Done():
		s.cancel()
		return ctx.Err()
	}
}

func (s *AsyncSender) worker() {
	defer s.wg.Done()
	for msg := range s.queue {
		s.deliver(msg)
	}
}

func (s *AsyncSender) deliver(msg Message) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("async email delivery panicked",
				"to_count", len(msg.To),
				"subject", msg.Subject,
				"panic", rec,
			)
		}
	}()

	jobCtx, cancel := context.WithTimeout(s.baseCtx, s.sendTimeout)
	defer cancel()

	if err := s.inner.Send(jobCtx, msg); err != nil {
		slog.Error("async email delivery failed",
			"to_count", len(msg.To),
			"subject", msg.Subject,
			"error", err,
		)
	}
}
