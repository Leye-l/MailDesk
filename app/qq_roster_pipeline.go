package main

import (
	"context"
	"sync"
	"time"
)

const qqRosterGroupConcurrency = 2
const qqRosterGroupStartInterval = 350 * time.Millisecond

type qqRosterMemberRead struct {
	members []qqRosterMember
}

// Only two slots exist, counting both requests and completed-but-unmerged
// results. The consumer releases a slot only after merging in original group
// order, so a slow early group cannot accumulate every later roster in memory.
type qqRosterMemberPipeline struct {
	ctx        context.Context
	cancel     context.CancelFunc
	client     *qqRosterClient
	groups     []qqRosterGroup
	results    [qqRosterGroupConcurrency]chan qqRosterMemberRead
	workers    sync.WaitGroup
	startMu    sync.Mutex
	lastStart  time.Time
	lastPassed <-chan struct{}
	errMu      sync.Mutex
	err        error
}

func startQQRosterMemberPipeline(parent context.Context, client *qqRosterClient, groups []qqRosterGroup) *qqRosterMemberPipeline {
	ctx, cancel := context.WithCancel(parent)
	ready := make(chan struct{})
	close(ready)
	p := &qqRosterMemberPipeline{ctx: ctx, cancel: cancel, client: client, groups: groups, lastPassed: ready}
	for index := range p.results {
		p.results[index] = make(chan qqRosterMemberRead, 1)
	}
	for index := range min(qqRosterGroupConcurrency, len(groups)) {
		p.launch(index)
	}
	return p
}

// launch/release are called only by the ordered consumer. A small chain orders
// start permits; the one shared gate spaces every new group request, rather
// than independently allowing one request per worker every 350ms.
func (p *qqRosterMemberPipeline) launch(index int) {
	if index >= len(p.groups) || p.ctx.Err() != nil {
		return
	}
	previous := p.lastPassed
	passed := make(chan struct{})
	p.lastPassed = passed
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		select {
		case <-previous:
		case <-p.ctx.Done():
			return
		}
		p.startMu.Lock()
		wait := time.Until(p.lastStart.Add(qqRosterGroupStartInterval))
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-timer.C:
			case <-p.ctx.Done():
				timer.Stop()
				p.startMu.Unlock()
				return
			}
		}
		if p.ctx.Err() != nil {
			p.startMu.Unlock()
			return
		}
		p.lastStart = time.Now()
		close(passed)
		p.startMu.Unlock()
		var members []qqRosterMember
		if err := p.client.call(p.ctx, "get_group_member_list", map[string]any{"group_id": p.groups[index].GroupID, "no_cache": true}, &members); err != nil {
			p.errMu.Lock()
			if p.err == nil {
				p.err = err
			}
			p.errMu.Unlock()
			p.cancel()
			return
		}
		select {
		case p.results[index%qqRosterGroupConcurrency] <- qqRosterMemberRead{members}:
		case <-p.ctx.Done():
		}
	}()
}

func (p *qqRosterMemberPipeline) next(index int) ([]qqRosterMember, error) {
	select {
	case <-p.ctx.Done():
	case result := <-p.results[index%qqRosterGroupConcurrency]:
		if p.ctx.Err() == nil {
			return result.members, nil
		}
	}
	p.errMu.Lock()
	defer p.errMu.Unlock()
	if p.err != nil {
		return nil, p.err
	}
	return nil, p.ctx.Err()
}

func (p *qqRosterMemberPipeline) release(index int) {
	p.launch(index + qqRosterGroupConcurrency)
}

func (p *qqRosterMemberPipeline) close() {
	p.cancel()
	p.workers.Wait()
	for _, slot := range p.results {
		select {
		case <-slot:
		default:
		}
	}
}
