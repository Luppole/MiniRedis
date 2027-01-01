package server

import (
	"net"
	"sync"
)

// maxQueuedOutput is how much a client may leave unread before it is
// disconnected. Without a limit, one stalled subscriber could use up all of the
// memory of the server.
const maxQueuedOutput = 32 << 20

// output is what is waiting to be sent to a client. Replies come from the
// goroutine of the client. Messages from pub/sub come from any goroutine, which
// must not wait for the network, so they are queued here and sent by another
// goroutine that starts with the first subscription.
type output struct {
	net net.Conn

	writing sync.Mutex // held while sending, taken before mu

	mu      sync.Mutex
	pending []byte
	spare   []byte
	wake    chan struct{}
	closed  bool
}

func (o *output) queue(data []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pending = append(o.pending, data...)
}

// push queues a message and has it sent in the background. A client that is too
// far behind is disconnected.
func (o *output) push(message []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	if len(o.pending)+len(message) > maxQueuedOutput {
		o.pending = nil
		_ = o.net.Close()
		return
	}
	o.pending = append(o.pending, message...)
	select {
	case o.wake <- struct{}{}:
	default: // it is already awake
	}
}

// startPushing makes push usable.
func (o *output) startPushing(wg *sync.WaitGroup) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.wake != nil || o.closed {
		return
	}
	wake := make(chan struct{}, 1)
	o.wake = wake
	wg.Go(func() {
		for range wake {
			if o.drain() != nil {
				_ = o.net.Close()
			}
		}
	})
}

// drain sends everything that is queued.
func (o *output) drain() error {
	o.writing.Lock()
	defer o.writing.Unlock()
	for {
		o.mu.Lock()
		data := o.pending
		o.pending, o.spare = o.spare[:0], nil
		o.mu.Unlock()
		if len(data) > 0 {
			if _, err := o.net.Write(data); err != nil {
				return err
			}
		}
		o.mu.Lock()
		if cap(data) <= 1<<20 {
			o.spare = data
		}
		empty := len(o.pending) == 0
		o.mu.Unlock()
		if empty {
			return nil
		}
	}
}

func (o *output) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.closed = true
	if o.wake != nil {
		close(o.wake)
	}
}
