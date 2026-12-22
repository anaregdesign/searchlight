// Package health owns the private probe listener for standalone commands.
package health

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"
)

type sample struct {
	ctx     context.Context
	done    chan struct{}
	ok      bool
	expires time.Time
}

type probes struct {
	ctx   context.Context
	check func(context.Context) bool
	mu    sync.Mutex
	last  *sample
}

func (p *probes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := r.URL.EscapedPath()
	switch {
	case path != "/livez" && path != "/readyz":
		w.WriteHeader(http.StatusNotFound)
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		w.Header().Set("Allow", "GET, HEAD")
		w.WriteHeader(http.StatusMethodNotAllowed)
	case path == "/readyz" && !p.ready(r.Context()):
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// Use a process deadline. A disconnected waiter cannot cancel another probe.
func (p *probes) acquire() *sample {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ctx.Err() != nil {
		return nil
	}
	if s := p.last; s != nil {
		select {
		case <-s.done:
			if time.Now().Before(s.expires) {
				return s
			}
		default:
			return s
		}
	}
	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Second)
	s := &sample{ctx: ctx, done: make(chan struct{})}
	p.last = s
	go func() {
		defer cancel()
		ok := p.check(ctx)
		deadline, _ := ctx.Deadline()
		now := time.Now()
		s.ok = ok && ctx.Err() == nil && now.Before(deadline)
		s.expires = now.Add(time.Second)
		close(s.done)
	}()
	return s
}

func (p *probes) ready(caller context.Context) bool {
	if p.check == nil {
		return p.ctx.Err() == nil
	}
	s := p.acquire()
	if s == nil {
		return false
	}
	select {
	case <-caller.Done():
		return false
	case <-s.done:
	case <-s.ctx.Done():
		// Both channels are closed for a published result.
		select {
		case <-s.done:
		default:
			return false
		}
	}
	return s.ok && p.ctx.Err() == nil
}

// Run supervises an optional listener alongside a service whose resources
// are already open. The callback owns shutdown of the business listener.
func Run(parent context.Context, addr string, check func(context.Context) bool, run func(context.Context) error) error {
	if addr == "" {
		return run(parent)
	}
	ln, err := (&net.ListenConfig{}).Listen(parent, "tcp", addr)
	if err != nil {
		return err
	}
	ctx, drain := context.WithCancel(parent)
	defer drain()
	p := &probes{ctx: ctx, check: check}
	srv := &http.Server{Handler: p, DisableGeneralOptionsHandler: true, ReadTimeout: 2 * time.Second, WriteTimeout: 3 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 4096}
	stopped := make(chan error, 1)
	go func() {
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		drain()
		stopped <- err
	}()
	err = run(ctx)
	drain()
	closeErr := srv.Close()
	serveErr := <-stopped
	// No new check can start after cancellation. Join even if the HTTP
	// connection closed so the caller can safely release its storage client.
	p.mu.Lock()
	last := p.last
	p.mu.Unlock()
	if last != nil {
		<-last.done
	}
	return errors.Join(err, closeErr, serveErr)
}
