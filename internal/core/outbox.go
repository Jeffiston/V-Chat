package core

import (
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/Jeffiston/V-Chat/internal/p2p"
	"github.com/Jeffiston/V-Chat/internal/store"
)

const (
	minBackoff = 2 * time.Second
	maxBackoff = 60 * time.Second
)

// errDrop marks an outbox item that can never be delivered.
var errDrop = errors.New("undeliverable")

// kick starts draining the outbox of peer if it is online and not backing off.
func (s *Service) kick(peer string) {
	s.mu.Lock()
	if s.ctx.Err() != nil { // shutting down
		s.mu.Unlock()
		return
	}
	if _, online := s.online[peer]; !online {
		s.mu.Unlock()
		return
	}
	w := s.workers[peer]
	if w == nil {
		w = &worker{}
		s.workers[peer] = w
	}
	if w.running {
		w.dirty = true
		s.mu.Unlock()
		return
	}
	if time.Now().Before(w.retryAt) {
		s.mu.Unlock()
		return
	}
	w.running = true
	w.dirty = false
	s.mu.Unlock()
	go s.drain(peer)
}

// drain delivers the peer's queued items in order until the queue is empty
// or a delivery fails.
func (s *Service) drain(peer string) {
	for {
		it, err := s.st.NextOutbox(peer)
		if err != nil {
			s.logf("outbox: %v", err)
			s.finishDrain(peer, err)
			return
		}
		if it == nil {
			s.mu.Lock()
			w := s.workers[peer]
			if w.dirty {
				w.dirty = false
				s.mu.Unlock()
				continue
			}
			w.running = false
			w.backoff = 0
			s.mu.Unlock()
			return
		}
		p, err := s.st.Peer(peer)
		if err != nil || p == nil || p.Addr == "" || p.Port == 0 {
			s.finishDrain(peer, errors.New("peer address unknown"))
			return
		}
		err = s.deliver(p, it)
		switch {
		case err == nil:
		case errors.Is(err, errDrop), errors.Is(err, p2p.ErrRejected):
			s.logf("outbox: dropping item %d for %s: %v", it.Seq, peer[:8], err)
		default:
			_ = s.st.OutboxFailed(it.Seq, err.Error())
			s.finishDrain(peer, err)
			return
		}
		if err := s.st.DeleteOutbox(it.Seq); err != nil {
			s.finishDrain(peer, err)
			return
		}
		if it.Ref != "" {
			if left, err := s.st.DecPending(it.Ref); err == nil && left == 0 {
				if m, err := s.st.Message(it.Ref); err == nil && m != nil {
					// Usually "delivered"; "read" if a receipt raced ahead of this ack.
					s.Bus.Publish(Event{Type: "status", Data: map[string]string{"id": it.Ref, "status": messageStatus(m)}})
				}
			}
		}
	}
}

func (s *Service) finishDrain(peer string, cause error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.workers[peer]
	w.running = false
	if w.backoff == 0 {
		w.backoff = minBackoff
	} else if w.backoff *= 2; w.backoff > maxBackoff {
		w.backoff = maxBackoff
	}
	w.retryAt = time.Now().Add(w.backoff)
	s.logf("outbox: delivery to %s failed (%v); retry in %s", peer[:8], cause, w.backoff)
	backoff := w.backoff
	time.AfterFunc(backoff, func() { s.kick(peer) })
}

func (s *Service) deliver(p *store.Peer, it *store.OutboxItem) error {
	s.mu.Lock()
	ctx := s.ctx
	s.mu.Unlock()
	var env envelope
	if err := json.Unmarshal(it.Payload, &env); err != nil {
		return errDrop
	}
	if env.Msg != nil && env.Msg.File != nil {
		hash := env.Msg.File.Hash
		has, err := s.client.HasBlob(ctx, p.Addr, p.Port, p.ID, hash)
		if err != nil {
			return err
		}
		if !has {
			f, err := s.blobs.Open(hash)
			if errors.Is(err, os.ErrNotExist) {
				return errDrop
			}
			if err != nil {
				return err
			}
			info, err := f.Stat()
			if err != nil {
				f.Close()
				return err
			}
			err = s.client.PutBlob(ctx, p.Addr, p.Port, p.ID, hash, f, info.Size())
			f.Close()
			if err != nil {
				return err
			}
		}
	}
	return s.client.PostEnvelope(ctx, p.Addr, p.Port, p.ID, it.Payload)
}
